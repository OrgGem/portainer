package docker

import (
	"context"
	"maps"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/images"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/api/logs"

	"github.com/Masterminds/semver/v3"
	"github.com/docker/docker/api/types"
	dockercontainer "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/google/uuid"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
)

// CPURecovery provides a verified baseline when recreating an adjusted container.
type CPURecovery interface {
	RecreateCPU(daemon, id string, current *dockercontainer.HostConfig) (int64, error)
	CarryRecreateCPU(daemon, oldID, newID string, current *dockercontainer.HostConfig, ceiling int64) error
}

type ContainerService struct {
	linksReady  chan struct{}
	CPURecovery CPURecovery
	factory     *dockerclient.ClientFactory
	dataStore   dataservices.DataStore
}

func NewContainerService(factory *dockerclient.ClientFactory, dataStore dataservices.DataStore) *ContainerService {
	return &ContainerService{
		linksReady: make(chan struct{}, 1),
		factory:    factory,
		dataStore:  dataStore,
	}
}

// applyVersionConstraint uses the version to apply a transformation function to
// the value when the constraint is satisfied
func applyVersionConstraint[T any](currentVersion, versionConstraint string, value T, transform func(T) T) (T, error) {
	newValue := value

	constraint, err := semver.NewConstraint(versionConstraint)
	if err != nil {
		return newValue, errors.New("invalid version constraint specified")
	}

	currentVer, err := semver.NewVersion(currentVersion)
	if err != nil {
		log.Warn().Err(err).Msg("Unable to parse the Docker client version")

		return newValue, nil
	}

	if satisfiesConstraint, _ := constraint.Validate(currentVer); satisfiesConstraint {
		newValue = transform(value)
	}

	return newValue, nil
}

func clearMacAddrs(n network.NetworkingConfig) network.NetworkingConfig {
	netConfig := network.NetworkingConfig{
		EndpointsConfig: make(map[string]*network.EndpointSettings),
	}

	for k := range n.EndpointsConfig {
		endpointConfig := n.EndpointsConfig[k].Copy()
		endpointConfig.MacAddress = ""
		netConfig.EndpointsConfig[k] = endpointConfig
	}

	return netConfig
}

// Recreate a container
func (c *ContainerService) Recreate(ctx context.Context, endpoint *portainer.Endpoint, containerId string, forcePullImage bool, imageTag, nodeName string) (_ *types.ContainerJSON, retErr error) {
	cli, err := c.factory.CreateClient(endpoint, nodeName, nil)
	if err != nil {
		return nil, errors.Wrap(err, "create client error")
	}
	defer logs.CloseAndLogErr(cli)

	log.Debug().Str("container_id", containerId).Msg("starting to fetch container information")

	container, _, err := cli.ContainerInspectWithRaw(ctx, containerId, true)
	if err != nil {
		return nil, errors.Wrap(err, "fetch container information error")
	}

	// Docker also accepts names and short IDs. Rollback must always
	// address the original ID, even after its name has been reused.
	if container.ContainerJSONBase == nil || container.ID == "" || container.Name == "" || container.State == nil || container.Config == nil || container.HostConfig == nil || container.NetworkSettings == nil {
		return nil, errors.New("cannot verify the container identity and network configuration before recreation")
	}
	// Docker deletes --rm containers on Stop, making rollback impossible.
	if container.HostConfig.AutoRemove {
		return nil, errors.New("cannot recreate an auto-remove container safely. Aborted before Stop")
	}
	for name, net := range container.NetworkSettings.Networks {
		if name == "" || net == nil || net.NetworkID == "" {
			return nil, errors.New("cannot verify the attached networks before Stop")
		}
	}
	containerId = container.ID
	original := container
	container = recreateInput(original)

	log.Debug().Str("image", container.Config.Image).Msg("starting to parse image")
	img, err := images.ParseImage(images.ParseImageOptions{
		Name: container.Config.Image,
	})
	if err != nil {
		return nil, errors.Wrap(err, "parse image error")
	}

	if imageTag != "" {
		if err := img.WithTag(imageTag); err != nil {
			return nil, errors.Wrapf(err, "set image tag error %s", imageTag)
		}

		log.Debug().Str("image", container.Config.Image).Msg("new image with tag")

		container.Config.Image = img.FullName()
	}

	target := runtimepolicy.Quarantine{ID: container.ID, Name: container.Name}
	// 1. pull image if you need force pull
	if forcePullImage {
		if runtimepolicy.Eligible(endpoint) && runtimepolicy.HasAnyQuarantines() {
			info, err := cli.Info(ctx)
			if err != nil {
				return nil, err
			}
			if err := runtimepolicy.CheckQuarantine(info.ID, target); err != nil {
				return nil, err
			}
		}
		puller := images.NewPuller(cli, images.NewRegistryClient(c.dataStore), c.dataStore)
		if err := puller.Pull(ctx, img); err != nil {
			return nil, errors.Wrapf(err, "pull image error %s", img.FullName())
		}
	}

	// Reserve the replacement before stopping a healthy container. A failed
	// admission must leave the running workload untouched.
	var admission *runtimepolicy.Admission
	managed := IsManagedInfrastructureContainer(container)
	if runtimepolicy.Eligible(endpoint) && managed && runtimepolicy.HasQuarantineGuard() {
		// Infrastructure bypasses ordinary resource limits. Its independent
		// memory quarantine still applies to a direct recreate.
		info, err := cli.Info(ctx)
		if err != nil {
			return nil, err
		}
		hold, err := runtimepolicy.BeginLifecycle(ctx, info.ID, target)
		if err != nil {
			return nil, err
		}
		defer hold.Close()
	}
	if runtimepolicy.Eligible(endpoint) && !managed {
		policy, err := RuntimePolicy(c.dataStore, endpoint)
		if err != nil {
			return nil, errors.Wrap(err, "read runtime resource policy")
		}
		admission, err = runtimepolicy.BeginReplacement(ctx, cli, policy)
		if err != nil {
			return nil, err
		}
		if admission != nil {
			defer admission.Close()
			if err := runtimepolicy.CheckQuarantine(admission.DaemonID(), target); err != nil {
				return nil, err
			}
		}
		baseline, err := c.replacementCPU(ctx, cli, admission, &container)
		if err != nil {
			return nil, err
		}
		if admission != nil && !admission.TrackingOnly() {
			admission.ReplaceContainer(container.ID, container.HostConfig)
			admission.SetRecreateEndpoint(endpoint.ID)
			admission.SetOriginalNetworks(container.NetworkSettings)
			admission.ReserveRollbackMemory(container.State != nil && container.State.Running, container.HostConfig)
			if baseline > 0 {
				if err := admission.RestoreCPUForReplacement(container.HostConfig, container.Config.Labels, baseline); err != nil {
					return nil, err
				}
			}
			if container.Config.Labels == nil {
				container.Config.Labels = make(map[string]string)
			}
			labels := container.Config.Labels
			if err := admission.ApplyTo(container.HostConfig, labels, 1, container.Name, labels["com.docker.compose.project"], labels["com.docker.compose.service"]); err != nil {
				return nil, err
			}
			if err := admission.ReserveDeployment(); err != nil {
				return nil, err
			}
		} else if !policy.Enabled {
			// A replacement outside the policy must not inherit the old reservation.
			delete(container.Config.Labels, runtimepolicy.Label)
		}
	}

	op := recreateOperation{cli: cli, admission: admission, original: original, detached: map[string]*network.EndpointSettings{}}
	if err := op.beforeStop(ctx); err != nil {
		admission.CompleteRestore()
		return nil, err
	}
	stopErr := cli.ContainerStop(ctx, containerId, dockercontainer.StopOptions{})
	if stopErr != nil && !uncertainStop(stopErr) {
		// An explicit refusal cannot stop the workload. Do not run rollback
		// against a container an operator might have stopped independently.
		admission.CompleteRestore()
		return nil, errors.Wrap(stopErr, "stop container error")
	}
	defer op.rollbackOnError(ctx, &retErr)
	if stopErr != nil {
		op.stopUncertain = op.original.State.Running
		return nil, errors.Wrap(stopErr, "stop container error")
	}
	if err := op.confirmStop(ctx); err != nil {
		return nil, err
	}

	// 3. rename the current container
	log.Debug().Str("container_id", containerId).Msg("starting to rename the container")
	if err := cli.ContainerRename(ctx, containerId, container.Name+"-old"); err != nil {
		return nil, errors.Wrap(err, "rename container error")
	}

	initialNetwork := network.NetworkingConfig{
		EndpointsConfig: make(map[string]*network.EndpointSettings),
	}

	// 4. disconnect all networks from the current container
	for name, network := range container.NetworkSettings.Networks {
		// This allows new container to use the same IP address if specified
		op.detached[name] = network
		if err := cli.NetworkDisconnect(ctx, network.NetworkID, containerId, true); err != nil {
			return nil, errors.Wrap(err, "disconnect network from old container error")
		}

		// 5. get the first network attached to the current container
		if len(initialNetwork.EndpointsConfig) == 0 {
			// Retrieve the first network that is linked to the present container, which
			// will be utilized when creating the container.
			initialNetwork.EndpointsConfig[name] = network
		}
	}

	log.Debug().Str("container", strings.TrimPrefix(container.Name, "/")).Msg("starting to create a new container")

	// 6. create a new container
	// when a container is created without a network, docker connected it by default to the
	// bridge network with a random IP, also it can only connect to one network on creation.
	// to retain the same network settings we have to connect on creation to one of the old
	// container's networks, and connect to the other networks after creation.
	// see: https://portainer.atlassian.net/browse/EE-5448

	// Docker API < 1.44 does not support specifying MAC addresses
	// https://github.com/moby/moby/blob/6aea26b431ea152a8b085e453da06ea403f89886/client/container_create.go#L44-L46
	initialNetwork, err = applyVersionConstraint(cli.ClientVersion(), "< 1.44", initialNetwork, clearMacAddrs)
	if err != nil {
		return nil, err
	}

	// An interrupted Create may never return its ID. Give only this
	// replacement an immutable operation marker, including on re-recreate.
	replacement := *container.Config
	replacement.Labels = maps.Clone(container.Config.Labels)
	if replacement.Labels == nil {
		replacement.Labels = make(map[string]string)
	}
	op.creationID = uuid.NewString()
	replacement.Labels[recreateLabel] = op.creationID
	create, err := cli.ContainerCreate(ctx, &replacement, container.HostConfig, &initialNetwork, nil, container.Name)
	if err != nil {
		return nil, errors.Wrap(err, "create container error")
	}

	if create.ID == "" || create.ID == containerId {
		return nil, errors.New("Docker did not identify the replacement container")
	}
	op.newID = create.ID
	if admission != nil {
		admission.CommitReplacement(create.ID)
	}

	newContainerId := create.ID

	// The old ID can still roll back. Persist a separate recovery record
	// for the new ID before starting it, while it cannot serve traffic.
	if admission != nil && admission.DeferredCPU() > 0 {
		if err := c.CPURecovery.CarryRecreateCPU(admission.DaemonID(), container.ID, newContainerId, container.HostConfig, admission.DeferredCPU()); err != nil {
			return nil, errors.Wrap(err, "preserve temporary CPU limit")
		}
	}

	// 7. connect to networks
	// docker can connect to only one network at creation, so we need to connect to networks after creation
	// see https://github.com/moby/moby/issues/17750
	log.Debug().Str("container_id", newContainerId).Msg("connecting networks to container")
	networks := container.NetworkSettings.Networks
	for key, network := range networks {
		if _, ok := initialNetwork.EndpointsConfig[key]; ok {
			// skip the network that is used during container creation
			continue
		}

		if err := cli.NetworkConnect(ctx, network.NetworkID, newContainerId, network); err != nil {
			return nil, errors.Wrap(err, "connect container network error")
		}
	}

	item, startErr := op.start(ctx, container.HostConfig)
	// Persist the handoff before Admission.Close settles the recovery journal.
	// The daemon may have confirmed Start and removal even when the final
	// inspect response is lost. Never transfer on an ambiguous Start.
	var handoff *RecreateHandoffError
	if startErr != nil && !errors.As(startErr, &handoff) {
		if op.started {
			if queueErr := c.retryRecreateHandoff(endpoint, nodeName, &op); queueErr != nil {
				return nil, errors.Wrap(queueErr, startErr.Error())
			}
		}
		return nil, startErr
	}
	if endpoint.ID > 0 && c.dataStore != nil {
		if err := TransferRecreatedContainer(c.dataStore.Connection(), endpoint.ID, containerId, op.newID); err != nil {
			pending := op.pending("cannot transfer webhook and resource control")
			if queueErr := c.retryRecreateHandoff(endpoint, nodeName, &op); queueErr != nil {
				return nil, errors.Wrap(queueErr, pending.Error())
			}
			return nil, errors.Wrap(err, pending.Error())
		}
	}
	admission.CompleteHandoff()
	return item, startErr
}

// A pull or an admission wait can outlast a controller tick. Re-inspect under
// the admission lock so a temporary throttle is not treated as a new baseline.
func (c *ContainerService) replacementCPU(ctx context.Context, cli *client.Client, admission *runtimepolicy.Admission, old *dockercontainer.InspectResponse) (int64, error) {
	if c.CPURecovery == nil || !runtimepolicy.HasManagedHistory() {
		return 0, nil
	}
	var daemon string
	if admission != nil {
		daemon = admission.DaemonID()
	} else {
		info, err := cli.Info(ctx)
		if err != nil {
			return 0, errors.Wrap(err, "check Docker host before recreation")
		}
		daemon = info.ID
	}
	if !runtimepolicy.HasHostLimits(daemon) {
		return 0, nil
	}
	latest, err := cli.ContainerInspect(ctx, old.ID)
	if err != nil {
		return 0, errors.Wrap(err, "verify current limits before recreation")
	}
	if latest.ContainerJSONBase == nil || latest.HostConfig == nil || latest.ID != old.ID || latest.State == nil || latest.Name != old.Name {
		return 0, errors.New("Docker did not confirm the current container configuration")
	}
	old.HostConfig = latest.HostConfig
	old.State = latest.State
	baseline, err := c.CPURecovery.RecreateCPU(daemon, old.ID, old.HostConfig)
	if err == nil && baseline > 0 && (admission == nil || admission.TrackingOnly()) {
		return 0, errors.New("finish pending CPU recovery before recreating this container")
	}
	return baseline, err
}
