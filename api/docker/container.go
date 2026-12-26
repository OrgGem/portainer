package docker

import (
	"context"
	"strings"
	"time"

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
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
)

// CPURecovery provides a verified baseline when recreating an adjusted container.
type CPURecovery interface {
	RecreateCPU(daemon, id string, current *dockercontainer.HostConfig) (int64, error)
	CarryRecreateCPU(daemon, oldID, newID string, current *dockercontainer.HostConfig, ceiling int64) error
}

type ContainerService struct {
	CPURecovery CPURecovery
	factory     *dockerclient.ClientFactory
	dataStore   dataservices.DataStore
}

func NewContainerService(factory *dockerclient.ClientFactory, dataStore dataservices.DataStore) *ContainerService {
	return &ContainerService{
		factory:   factory,
		dataStore: dataStore,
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
func (c *ContainerService) Recreate(ctx context.Context, endpoint *portainer.Endpoint, containerId string, forcePullImage bool, imageTag, nodeName string) (*types.ContainerJSON, error) {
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
	if container.ContainerJSONBase == nil || container.ID == "" || container.Name == "" || container.Config == nil || container.HostConfig == nil || container.NetworkSettings == nil {
		return nil, errors.New("cannot verify the container identity and network configuration before recreation")
	}
	for _, net := range container.NetworkSettings.Networks {
		if net == nil {
			return nil, errors.New("cannot verify the attached networks before recreation")
		}
	}
	containerId = container.ID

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

	// 1. pull image if you need force pull
	if forcePullImage {
		puller := images.NewPuller(cli, images.NewRegistryClient(c.dataStore), c.dataStore)
		if err := puller.Pull(ctx, img); err != nil {
			return nil, errors.Wrapf(err, "pull image error %s", img.FullName())
		}
	}

	// Reserve the replacement before stopping a healthy container. A failed
	// admission must leave the running workload untouched.
	var admission *runtimepolicy.Admission
	if runtimepolicy.Eligible(endpoint) && !IsManagedInfrastructureContainer(container) {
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
		}
		baseline, err := c.replacementCPU(ctx, cli, admission, &container)
		if err != nil {
			return nil, err
		}
		if admission != nil && !admission.TrackingOnly() {
			admission.ReplaceContainer(container.ID, container.HostConfig)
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

	// 2. stop the current container
	log.Debug().Str("container_id", containerId).Msg("starting to stop the container")
	if err := cli.ContainerStop(ctx, containerId, dockercontainer.StopOptions{}); err != nil {
		return nil, errors.Wrap(err, "stop container error")
	}

	// Install the rollback before rename and network changes. Only undo
	// completed steps, and never start a previously stopped container.
	restore, renamed := true, false
	var detached []*network.EndpointSettings
	defer func() {
		if !restore {
			return
		}
		rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		log.Debug().Str("container_id", containerId).Msg("restoring the previous container")
		if renamed {
			if err := cli.ContainerRename(rollback, containerId, container.Name); err != nil {
				log.Warn().Err(err).Msg("failure to restore the container name")
			}
		}
		for _, net := range detached {
			if err := cli.NetworkConnect(rollback, net.NetworkID, containerId, net); err != nil {
				log.Warn().Err(err).Msg("failure to reconnect the previous container")
			}
		}
		if container.State != nil && container.State.Running {
			if err := cli.ContainerStart(rollback, containerId, dockercontainer.StartOptions{}); err != nil {
				log.Warn().Err(err).Msg("failure to restart the previous container")
			}
		}
	}()

	// 3. rename the current container
	log.Debug().Str("container_id", containerId).Msg("starting to rename the container")
	if err := cli.ContainerRename(ctx, containerId, container.Name+"-old"); err != nil {
		return nil, errors.Wrap(err, "rename container error")
	}

	renamed = true

	initialNetwork := network.NetworkingConfig{
		EndpointsConfig: make(map[string]*network.EndpointSettings),
	}

	// 4. disconnect all networks from the current container
	for name, network := range container.NetworkSettings.Networks {
		// This allows new container to use the same IP address if specified
		if err := cli.NetworkDisconnect(ctx, network.NetworkID, containerId, true); err != nil {
			return nil, errors.Wrap(err, "disconnect network from old container error")
		}

		detached = append(detached, network)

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

	create, err := cli.ContainerCreate(ctx, container.Config, container.HostConfig, &initialNetwork, nil, container.Name)
	if err != nil {
		return nil, errors.Wrap(err, "create container error")
	}

	if admission != nil {
		admission.CommitReplacement(create.ID)
	}

	defer func() {
		if !restore {
			return
		}

		log.Debug().Str("container_id", create.ID).Msg("removing the new container")

		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := cli.ContainerStop(cleanup, create.ID, dockercontainer.StopOptions{}); err != nil {
			log.Warn().Err(err).Msg("failure to stop container")
		}

		if err := cli.ContainerRemove(cleanup, create.ID, dockercontainer.RemoveOptions{}); err != nil {
			log.Warn().Err(err).Msg("failure to remove container")
		}
	}()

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

	// 8. start the new container
	log.Debug().Str("container_id", newContainerId).Msg("starting the new container")
	if err := cli.ContainerStart(ctx, newContainerId, dockercontainer.StartOptions{}); err != nil {
		return nil, errors.Wrap(err, "start container error")
	}

	// 9. delete the old container
	log.Debug().Str("container_id", containerId).Msg("starting to remove the old container")
	removeErr := cli.ContainerRemove(ctx, containerId, dockercontainer.RemoveOptions{})

	// The replacement is running. A failed cleanup must not tear it down,
	// but retain the prior reservation until inventory confirms the result.
	restore = false
	if removeErr != nil {
		log.Warn().Err(removeErr).Msg("failure to remove the previous container after recreation")
	} else if admission != nil {
		admission.CompleteReplacement()
	}

	newContainer, _, err := cli.ContainerInspectWithRaw(ctx, newContainerId, true)
	if err != nil {
		return nil, errors.Wrap(err, "fetch container information error")
	}

	return &newContainer, nil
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
	if latest.ContainerJSONBase == nil || latest.HostConfig == nil || latest.ID != old.ID {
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
