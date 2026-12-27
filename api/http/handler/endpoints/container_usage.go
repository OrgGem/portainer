package endpoints

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	portainer "github.com/portainer/portainer/api"
	rm "github.com/portainer/portainer/api/docker/resourcemetrics"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

const (
	diskUsagePath = "/system/df?type=container&type=volume"
	// Docker walks every volume to size it, which can take far longer than any
	// request should. The result is computed in the background and cached.
	diskUsageTimeout = 2 * time.Minute
	// How long a finished measurement still waits for sizes which are close.
	diskUsageGrace = time.Second
)

var diskUsageCache = rm.GetOptions{
	TTL:      2 * time.Minute,
	StaleTTL: 30 * time.Minute,
	NegTTL:   time.Minute,
	Slow:     true,
}

// nodeData is what containers of one Docker host share.
type nodeData struct {
	info    rm.Info
	infoErr error
	disk    rm.DiskUsage
	diskAt  time.Time
	diskErr error
}

// containerUsage describes one container. disk is nil when sizes are not known.
func containerUsage(inspect rm.Inspect, info rm.Info, infoErr error, stats *rm.Stats, disk *rm.DiskUsage, diskAt time.Time) rm.Usage {
	u := rm.Container(inspect, info, stats, disk)
	if disk != nil {
		u.StorageSampledAt = &diskAt
	}
	if infoErr != nil {
		u.Notes = append(u.Notes, "Host capacity unavailable")
	}
	if inspect.State.Running && stats == nil {
		u.Notes = append(u.Notes, "Live container statistics unavailable")
	}
	return u
}

func unknownUsage(at time.Time, note string) rm.Usage {
	return rm.Usage{
		SampledAt: at,
		CPU:       rm.Unknown("cores", "usage unavailable"),
		Memory:    rm.Unknown("bytes", "usage unavailable"),
		Mounts:    []rm.Mount{},
		State:     "running",
		Source:    "Docker Engine",
		Notes:     []string{note},
	}
}

// @id EndpointContainersMetrics
// @summary Get resource usage of all running containers
// @description Return CPU, memory and storage usage of every running container the user can see, in one request.
// @description Volume and writable layer sizes are computed in the background: storagePending is set until they are known.
// @description Shared filesystem capacity is only returned by the single container operation.
// @description **Access policy**: restricted
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param id path int true "Environment identifier"
// @success 200 {object} resourcemetrics.ContainerUsages "Usage by container identifier"
// @failure 400 "Invalid environment"
// @failure 403 "Access denied"
// @failure 404 "Environment not found"
// @failure 500 "Server error"
// @failure 502 "Docker metrics source unavailable"
// @failure 504 "Docker did not answer in time"
// @router /endpoints/{id}/containers/metrics [get]
func (h *Handler) containersMetrics(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	ep, m, herr := h.metricsReader(r.WithContext(ctx))
	if herr != nil {
		return herr
	}

	// The list is never cached: it is what Docker lets this user see right now.
	var list []dockerWorkload
	if _, err := m.read("/containers/json", &list, 0); err != nil {
		var upstream metricsHTTPError
		if errors.As(err, &upstream) && upstream.status == http.StatusForbidden {
			return httperror.Forbidden("Permission denied", nil)
		}
		return &httperror.HandlerError{StatusCode: http.StatusBadGateway, Message: "Container metrics source unavailable", Err: err}
	}

	swarm := ep.Type == portainer.AgentOnDockerEnvironment && (len(ep.Snapshots) == 0 || ep.Snapshots[0].Swarm)
	refs := make([]containerRef, 0, len(list))
	nodes := map[string]*nodeData{}
	for _, c := range list {
		if len(c.ID) != 64 || !metricsContainerID.MatchString(c.ID) {
			continue
		}
		ref := containerRef{id: c.ID}
		if node := c.Portainer.Agent.NodeName; swarm && metricsAgentTarget.MatchString(node) {
			ref.node = node
		}
		refs = append(refs, ref)
		nodes[ref.node] = &nodeData{}
	}

	diskCtx, stopWaiting := context.WithCancel(ctx)
	defer stopWaiting()
	var wg sync.WaitGroup
	for node, data := range nodes {
		reader := m.forNode(node)
		wg.Go(func() {
			_, data.infoErr = reader.read("/info", &data.info, 30*time.Second)
		})
		wg.Go(func() {
			data.diskAt, data.diskErr = reader.readWithOpts(diskCtx, diskUsagePath, &data.disk, diskUsageCache, diskUsageTimeout)
		})
	}

	set, err := h.containerSamples.sample(m, refs)
	if err != nil {
		stopWaiting()
		wg.Wait()
		status := http.StatusBadGateway
		if errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		return &httperror.HandlerError{StatusCode: status, Message: "Container metrics unavailable", Err: err}
	}
	grace := time.AfterFunc(diskUsageGrace, stopWaiting)
	defer grace.Stop()
	wg.Wait()

	result := rm.ContainerUsages{SampledAt: set.at, Containers: make(map[string]rm.Usage, len(refs))}
	if result.SampledAt.IsZero() {
		result.SampledAt = time.Now().UTC()
	}
	for _, ref := range refs {
		data := nodes[ref.node]
		// Waiting was abandoned; the computation itself carries on.
		pending := errors.Is(data.diskErr, context.Canceled) && ctx.Err() == nil
		result.StoragePending = result.StoragePending || pending

		sample, ok := set.samples[ref.id]
		if !ok || !sample.inspected {
			result.Containers[ref.id] = unknownUsage(result.SampledAt, "Container details unavailable")
			continue
		}
		var disk *rm.DiskUsage
		if data.diskErr == nil {
			disk = &data.disk
		}
		u := containerUsage(sample.inspect, data.info, data.infoErr, sample.stats, disk, data.diskAt)
		if data.diskErr != nil && !pending {
			u.Notes = append(u.Notes, "Storage data unavailable")
		}
		result.Containers[ref.id] = u
	}
	w.Header().Set("Cache-Control", "no-store")
	return response.JSON(w, result)
}
