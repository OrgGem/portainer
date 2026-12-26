package endpoints

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/adaptive"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
)

func (h *Handler) StartResourcePolicies(ctx context.Context) error {
	c, err := adaptive.New(h.DataStore, h.DockerClientFactory, h.policyMetrics, h.policyMemory)
	if err != nil {
		return err
	}
	h.Adaptive = c
	go c.Run(ctx)
	return nil
}

func (h *Handler) policyMetrics(ctx context.Context, ep *portainer.Endpoint, info system.Info) (resourcemetrics.Usage, error) {
	if ep.Type == portainer.AgentOnDockerEnvironment {
		u, err := h.DockerClientFactory.AgentHostMetrics(ctx, ep)
		if err != nil {
			return resourcemetrics.Usage{}, err
		}
		if u.SourceSampledAt.IsZero() {
			return resourcemetrics.Usage{}, errors.New("missing comparable Agent sample time")
		}
		// Older Agents stamped the entire scan after reading storage. Their
		// RAM read can predate that time by up to the full scan timeout.
		// Compare the Agent timestamps before adjusting the server estimate.
		if u.StorageSampledAt == nil || !u.StorageSampledAt.After(u.SourceSampledAt) {
			u.SampledAt = u.SampledAt.Add(-resourcemetrics.HostSampleTimeout)
		}
		return u, nil
	}
	root := localMetricsRoot(ep)
	if root == "" {
		return resourcemetrics.Usage{}, errors.New("missing local host metrics mount")
	}
	return h.localHostSample(ctx, root, resourcemetrics.Info{NCPU: info.NCPU, MemTotal: info.MemTotal, DockerRootDir: info.DockerRootDir})
}

// Local Host() contains no Docker workload data. Use one read-only host
// sample across authorized monitoring viewers and the admission controller.
func (h *Handler) localHostSample(ctx context.Context, root string, info resourcemetrics.Info) (resourcemetrics.Usage, error) {
	sample, err := h.resourceMetrics.Get(ctx, "local-host:"+root, 30*time.Second, func() ([]byte, error) {
		child, cancel := context.WithTimeout(context.WithoutCancel(ctx), resourcemetrics.HostSampleTimeout)
		defer cancel()
		u := resourcemetrics.Host(child, root, info)
		if err := child.Err(); err != nil {
			return nil, err
		}
		return json.Marshal(u)
	})
	var u resourcemetrics.Usage
	if err == nil {
		err = json.Unmarshal(sample.Data, &u)
	}
	return u, err
}

// Re-read only RAM during replacement admission. The monitoring cache is
// intentionally left untouched for dashboard viewers and pressure sampling.
func (h *Handler) policyMemory(ctx context.Context, ep *portainer.Endpoint) (resourcemetrics.MemorySnapshot, error) {
	if ep.Type == portainer.AgentOnDockerEnvironment {
		return h.DockerClientFactory.AgentHostMemory(ctx, ep)
	}
	root := localMetricsRoot(ep)
	if root == "" {
		return resourcemetrics.MemorySnapshot{}, errors.New("missing local host metrics mount")
	}
	return resourcemetrics.HostMemory(root)
}
