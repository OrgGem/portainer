package adaptive

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/errdefs"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

// Compare immediately before the write and verify the Engine's actual limits
// afterwards. A successful HTTP response alone is insufficient on a host with
// a missing cgroup controller.
func writeLimits(ctx context.Context, cli engine, id string, current, target Limits) error {
	cfg, err := UpdateFor(current, target)
	if err != nil {
		return err
	}
	before, err := cli.ContainerInspect(ctx, id)
	if err != nil || !running(before) || before.ID != id || LimitsFrom(before.HostConfig) != current {
		return errors.New("workload changed before update")
	}
	result, err := cli.ContainerUpdate(ctx, id, cfg)
	if err != nil {
		return errors.New("Docker update failed")
	}
	after, err := cli.ContainerInspect(ctx, id)
	if err != nil || !running(after) || after.ID != id || LimitsFrom(after.HostConfig) != target || len(result.Warnings) > 0 {
		return errors.New("Docker limit update was not confirmed")
	}
	return nil
}

func (c *Controller) apply(ctx context.Context, cli engine, id string, h *host, v Workload, base Limits) error {
	if h.Policy.Mode != "hybrid" {
		return errors.New("automatic updates require hybrid mode")
	}
	old, ok := h.Changes[v.ID]
	// Persist intent first. If the process stops here a mismatch suspends
	// future updates instead of guessing whether the daemon applied a change.
	h.Changes[v.ID] = checkpoint{Name: v.Name, Original: base, Applied: v.Proposed, At: time.Now().UTC()}
	if err := c.save(id, h.saved); err != nil {
		if ok {
			h.Changes[v.ID] = old
		} else {
			delete(h.Changes, v.ID)
		}
		return err
	}
	if err := writeLimits(ctx, cli, v.ID, v.Current, v.Proposed); err != nil {
		h.event(v.Name, "unconfirmed", err.Error()+". Review Docker before retrying.")
		return err
	}
	h.event(v.Name, "updated", fmt.Sprintf("%s · %.3f CPU · shares %d · RAM %d MiB · reservation %d MiB", v.Reason, float64(cpuLimit(v.Proposed))/nanoPerCPU, v.Proposed.CPUShares, v.Proposed.Memory>>20, v.Proposed.MemoryReservation>>20))
	return nil
}

func rollbackTarget(cp checkpoint, canRecover bool) Limits {
	target := cp.Original
	// Docker ignores zero-valued updates. Preserve new hard ceilings on
	// adopted containers. Never shrink live RAM, including during rollback.
	if cpuLimit(target) == 0 || !canRecover && cpuLimit(target) > cpuLimit(cp.Applied) {
		target.NanoCPUs = cp.Applied.NanoCPUs
		target.CPUQuota = cp.Applied.CPUQuota
	}
	target.Memory = cp.Applied.Memory
	target.MemorySwap = cp.Applied.MemorySwap
	if target.CPUShares == 0 && cp.Applied.CPUShares != 0 {
		target.CPUShares = 1024
	}
	if target.MemoryReservation == 0 && cp.Applied.MemoryReservation != 0 {
		target.MemoryReservation = minMemory
	}
	return target
}

func (c *Controller) restore(ctx context.Context, ep *portainer.Endpoint, info system.Info, h *host, cli engine) error {
	global, err := c.limits(ep)
	if err != nil {
		return err
	}
	global = global.Normalized()
	collector, err := c.collector(h.Owner)
	if err != nil {
		return err
	}
	for id, cp := range h.Changes {
		ins, err := cli.ContainerInspect(ctx, id)
		if errdefs.IsNotFound(err) {
			delete(h.Changes, id)
			continue
		}
		if err != nil || !running(ins) || id == collector || ins.ID != id || LimitsFrom(ins.HostConfig) != cp.Applied {
			h.event(cp.Name, "skipped", "Workload unavailable or changed outside the controller")
			continue
		}
		canRecover := ins.Config != nil && h.sample.Pressure == "normal" && time.Since(h.sample.At) < time.Duration(h.Policy.IntervalSeconds+15)*time.Second
		if ins.Config != nil {
			labels := ins.Config.Labels
			rule := h.Policy.RuleFor(ins.Name, labels["com.docker.compose.project"], labels["com.docker.compose.service"])
			total := int64(info.NCPU) * nanoPerCPU
			cpu, _, managed := runtimepolicy.Allocation(labels)
			bound := ceiling(part(total, min(global.CPUPercent, 100-h.Policy.ReserveCPU)), total, cpu, rule.MaxCPUPercent)
			if !managed || cpuLimit(cp.Original) > bound {
				canRecover = false
			}
		}
		target := rollbackTarget(cp, canRecover)
		if target != cp.Applied {
			if err := writeLimits(ctx, cli, id, cp.Applied, target); err != nil {
				h.event(cp.Name, "skipped", err.Error())
				continue
			}
		}
		delete(h.Changes, id)
		h.event(cp.Name, "rollback", "Restored safe settings. Kept hard RAM and protective CPU ceilings.")
	}
	h.message = "Rollback switched the host to Observe Only."
	if len(h.Changes) > 0 {
		h.message += " Some workloads were skipped. Check history."
	}
	return c.save(info.ID, h.saved)
}
