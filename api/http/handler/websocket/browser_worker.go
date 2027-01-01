package websocket

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/api/http/security"
	"github.com/rs/zerolog/log"
)

const (
	browserUser = "10001:10001"
	// Docker's name reservation enforces a single session across Local and
	// Agent endpoints pointing to the same daemon, including during startup.
	browserName   = "portainer-browser-session"
	browserMemory = 768 << 20
	browserCPU    = 500_000_000
	browserPIDs   = 512
)

type browserWorker struct {
	id, startedAt string
	bridge        []string
	noH264        bool
}

func browserTargetAllowed(c container.InspectResponse, id string) bool {
	if c.ContainerJSONBase == nil || c.ID != id || c.Config == nil || c.State == nil || c.HostConfig == nil ||
		!c.State.Running || c.State.Paused || c.State.Restarting || c.State.Dead || c.State.StartedAt == "" ||
		c.HostConfig.Privileged || c.HostConfig.NetworkMode.IsHost() || c.HostConfig.NetworkMode.IsContainer() ||
		docker.IsManagedInfrastructureContainer(c) {
		return false
	}
	labels := c.Config.Labels
	image := strings.ToLower(c.Config.Image)
	if labels["io.portainer.memory.protected"] == "true" || labels["io.portainer.agent"] == "true" ||
		labels["com.docker.swarm.service.id"] != "" || labels["io.portainer.browser.runtime"] != "" ||
		strings.Contains(image, "portainer/agent") || strings.Contains(image, "portainer/portainer") ||
		strings.Contains(image, "orggem/portainer") {
		return false
	}
	for _, mount := range c.Mounts {
		if strings.HasSuffix(mount.Source, "/docker.sock") || strings.HasSuffix(mount.Destination, "/docker.sock") {
			return false
		}
	}
	return true
}

func browserConfig(image string, req browserRequest, runtime browserRuntime) (*container.Config, *container.HostConfig) {
	init, pids := true, int64(browserPIDs)
	cfg := &container.Config{
		Image: image, User: browserUser, Entrypoint: runtime.entrypoint,
		Cmd: append([]string{req.url}, runtime.args...),
		Labels: map[string]string{
			docker.BrowserSessionLabel:      uuid.NewString(),
			"io.portainer.memory.protected": "false",
			"io.portainer.agent":            "false",
		},
	}
	host := &container.HostConfig{
		NetworkMode: container.NetworkMode("container:" + req.target),
		Init:        &init, ReadonlyRootfs: true, AutoRemove: true,
		CapDrop: []string{"ALL"}, CapAdd: runtime.capAdd, SecurityOpt: []string{"no-new-privileges"},
		Tmpfs:   runtime.tmpfs,
		ShmSize: 128 << 20, LogConfig: container.LogConfig{Type: "none"},
		Resources: container.Resources{Memory: browserMemory, NanoCPUs: browserCPU, PidsLimit: &pids},
	}
	return cfg, host
}

func browserHostSupported(info system.Info) bool {
	return info.ID != "" && info.OSType == "linux" && info.Swarm.LocalNodeState == "inactive" &&
		info.MemoryLimit && info.CPUCfsPeriod && info.CPUCfsQuota && info.PidsLimit && info.CgroupDriver != "none"
}

// Match the Docker daemon with its memory reader. A local client may point
// to a different socket, in which case this Server's meminfo is not its RAM.
func (h *Handler) browserMemoryAvailable(ctx context.Context, ep *portainer.Endpoint, extra int64) bool {
	var m resourcemetrics.MemorySnapshot
	var err error
	if ep.Type == portainer.AgentOnDockerEnvironment {
		m, err = h.DockerClientFactory.AgentHostMemory(ctx, ep)
	} else {
		endpointURL := os.Getenv("PORTAINER_METRICS_ENDPOINT_URL")
		if endpointURL == "" {
			endpointURL = "unix:///var/run/docker.sock"
		}
		if endpointURL != ep.URL {
			return false
		}
		m, err = resourcemetrics.HostMemory(os.Getenv("PORTAINER_METRICS_HOST_ROOT"))
	}
	return err == nil && browserHasHeadroom(m, extra)
}

func browserHasHeadroom(m resourcemetrics.MemorySnapshot, extra int64) bool {
	return m.Total > 0 && m.Available <= m.Total && m.Available >= extra+max(int64(512<<20), m.Total/10)
}

func (h *Handler) startBrowser(ctx context.Context, cli *client.Client, ep *portainer.Endpoint, req browserRequest, image string) (browserWorker, error) {
	var worker browserWorker
	info, err := cli.Info(ctx)
	if err != nil || !browserHostSupported(info) {
		return worker, errors.New("Requires standalone Linux Docker with memory, CPU and PID limit support.")
	}
	target, err := cli.ContainerInspect(ctx, req.target)
	if err != nil || !browserTargetAllowed(target, req.target) {
		return worker, errors.New("Select a running, unprivileged application with its own network namespace.")
	}
	reg, err := security.ReadExternalCollectorResources(h.DataStore.Connection(), ep.ID)
	if err != nil || reg.ContainerID == target.ID || reg.ProtectsContainer(target.ID, target.Mounts) {
		return worker, errors.New("Cannot open a browser on this protected target.")
	}
	// Resolve once on this host. No image pull, image choice or command from
	// the browser client, and no inherited anonymous image volumes.
	img, err := cli.ImageInspect(ctx, image)
	if err != nil || img.ID == "" || img.Config == nil {
		return worker, errors.New("Install the configured browser image on this host.")
	}
	runtime, err := browserRuntimeFor(img.Config.Labels, img.Config.Volumes)
	if err != nil {
		return worker, err
	}
	if !h.browserMemoryAvailable(ctx, ep, browserMemory) {
		return worker, errors.New("Insufficient available RAM or host metrics unavailable. Check the metrics mount.")
	}
	cfg, host := browserConfig(img.ID, req, runtime)
	if info.SwapLimit {
		host.MemorySwap = host.Memory
	}
	policy, err := docker.RuntimePolicy(h.DataStore, ep)
	if err != nil {
		return worker, errors.New("Cannot read the host resource policy.")
	}
	admission, err := runtimepolicy.BeginCreate(ctx, cli, policy)
	if err != nil {
		return worker, errors.New("Host resource policy denied browser creation.")
	}
	if admission != nil {
		defer admission.Close()
		if err := admission.ApplyTo(host, cfg.Labels, 1, browserName, "", ""); err != nil {
			return worker, errors.New("Insufficient resource budget for a browser session.")
		}
	}
	created, err := cli.ContainerCreate(ctx, cfg, host, nil, nil, browserName)
	if errdefs.IsConflict(err) {
		return worker, errors.New("A browser session is already reserved on this Docker host.")
	}
	if err != nil || !browserID.MatchString(created.ID) {
		// A timeout can lose the create response after Docker reserves the
		// name. Only recover the worker carrying this request's random label.
		recoverCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		left, inspectErr := cli.ContainerInspect(recoverCtx, browserName)
		if inspectErr == nil && left.ContainerJSONBase != nil && browserID.MatchString(left.ID) &&
			browserWorkerMatches(left, left.ID, cfg, host) {
			browserWorker{id: left.ID}.remove(cli)
		}
		return worker, errors.New("Cannot create the browser session.")
	}
	worker = browserWorker{id: created.ID, startedAt: target.State.StartedAt, bridge: runtime.bridge, noH264: runtime.noH264}
	success := false
	defer func() {
		if !success {
			worker.remove(cli)
		}
	}()
	if admission != nil {
		admission.Commit()
	}
	// Verify the applied limits before the worker can start. A driver may
	// accept the create request but drop unsupported resource constraints.
	actual, err := cli.ContainerInspect(ctx, worker.id)
	if err != nil || len(created.Warnings) > 0 || !browserWorkerMatches(actual, worker.id, cfg, host) {
		return worker, errors.New("Docker did not apply the required browser isolation or limits.")
	}
	if !h.browserTargetAlive(ctx, cli, ep.ID, req.target, worker.startedAt) {
		return worker, errors.New("Target changed during browser startup.")
	}
	if err = cli.ContainerStart(ctx, worker.id, container.StartOptions{}); err != nil {
		return worker, errors.New("Cannot start the browser session.")
	}
	success = true
	return worker, nil
}

func browserWorkerMatches(c container.InspectResponse, id string, cfg *container.Config, host *container.HostConfig) bool {
	if c.ContainerJSONBase == nil || c.ID != id || c.Image != cfg.Image || c.Config == nil ||
		c.Config.Labels[docker.BrowserSessionLabel] != cfg.Labels[docker.BrowserSessionLabel] ||
		c.Config.User != browserUser || c.HostConfig == nil || len(c.Mounts) != 0 ||
		!slices.Equal(c.Config.Entrypoint, cfg.Entrypoint) || !slices.Equal(c.Config.Cmd, cfg.Cmd) {
		return false
	}
	live := c.HostConfig
	return live.NetworkMode == host.NetworkMode && live.ReadonlyRootfs && live.AutoRemove && !live.Privileged &&
		live.Init != nil && *live.Init && sameCapabilities(live.CapAdd, host.CapAdd) && slices.Contains(live.CapDrop, "ALL") &&
		slices.Equal(live.SecurityOpt, host.SecurityOpt) && live.ShmSize == host.ShmSize && maps.Equal(live.Tmpfs, host.Tmpfs) &&
		live.Memory == host.Memory && (host.MemorySwap == 0 || live.MemorySwap == host.MemorySwap) && live.NanoCPUs == host.NanoCPUs &&
		live.PidsLimit != nil && *live.PidsLimit == browserPIDs && len(live.Binds) == 0 && len(live.Mounts) == 0
}

// Docker reports added capabilities with or without the CAP_ prefix.
func sameCapabilities(live, requested []string) bool {
	return slices.EqualFunc(live, requested, func(a, b string) bool {
		return strings.TrimPrefix(a, "CAP_") == strings.TrimPrefix(b, "CAP_")
	})
}

func (b browserWorker) remove(cli *client.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Never remove by name. A timed-out worker may have already been replaced.
	err := cli.ContainerRemove(ctx, b.id, container.RemoveOptions{Force: true, RemoveVolumes: true})
	if err != nil && !errdefs.IsNotFound(err) {
		log.Warn().Err(err).Str("container_id", b.id).Msg("Could not remove remote browser worker")
	}
}
