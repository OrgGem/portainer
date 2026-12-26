package adaptive

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

type retryState struct {
	failures int
	next     time.Time
}

// A failed update is retried no earlier than the next scheduled sample.
// Continued failures back off independently for each workload.
func (h *host) retry(id string) {
	if h.retries == nil {
		h.retries = map[string]retryState{}
	}
	r := h.retries[id]
	r.failures = min(6, r.failures+1)
	delay := min(600, h.Policy.IntervalSeconds<<(r.failures-1))
	r.next = time.Now().Add(time.Duration(delay) * time.Second)
	h.retries[id] = r
}

// Applied is always the last confirmed state. Recover the outcome of an
// interrupted update from Docker, even after a Server restart.
func (h *host) resolveIntent(id string, current Limits) {
	cp, ok := h.Changes[id]
	if !ok || cp.Pending == nil {
		return
	}
	switch current {
	case *cp.Pending:
		cp.Applied = current
		cp.At = time.Now().UTC()
		delete(h.retries, id)
	case cp.Applied:
		// An untouched first write has nothing to roll back.
		if cp.At.IsZero() {
			delete(h.Changes, id)
			return
		}
	default:
		// Preserve the last known state for the manual-drift check.
		h.event(cp.Name, "skipped", "Docker limits differ from both known states. Review manually.")
	}
	cp.Pending = nil
	h.Changes[id] = cp
}

func readLimits(ctx context.Context, cli engine, id string) (Limits, bool) {
	ins, err := cli.ContainerInspect(ctx, id)
	if err != nil || !running(ins) || ins.ID != id {
		return Limits{}, false
	}
	return LimitsFrom(ins.HostConfig), true
}

// Persist intent without claiming it was applied. Inspect even after an
// error response, since a lost reply can follow a successful Docker write.
func (c *Controller) writeLimits(ctx context.Context, cli engine, daemon string, h *host, work Workload, base Limits) (bool, error) {
	cfg, err := UpdateFor(work.Current, work.Proposed)
	if err != nil {
		h.event(work.Name, "skipped", err.Error())
		return false, nil
	}
	current, ok := readLimits(ctx, cli, work.ID)
	if !ok || current != work.Current {
		h.event(work.Name, "skipped", "Workload changed before update")
		return false, nil
	}
	old, hasOld := h.Changes[work.ID]
	cp := old
	if !hasOld {
		cp = checkpoint{Name: work.Name, Original: base, Applied: current}
	}
	if cp.recoveryCPU() == 0 && cpuLimit(work.Current) == 0 && cpuLimit(work.Proposed) > 0 {
		cp.ProtectedCPU = work.ProtectedCPU
	}
	target := work.Proposed
	cp.Pending = &target
	h.Changes[work.ID] = cp
	if err := c.save(daemon, h.saved); err != nil {
		if hasOld {
			h.Changes[work.ID] = old
		} else {
			delete(h.Changes, work.ID)
		}
		return false, err
	}
	// A repeated refusal may leave both Changes and the deduplicated
	// History identical to the start of this tick. Still clear the
	// persisted intent once Docker confirms the previous limits.
	h.needsSave = true
	res, writeErr := cli.ContainerUpdate(ctx, work.ID, cfg)
	now, confirmed := readLimits(ctx, cli, work.ID)
	if !confirmed {
		h.event(work.Name, "unconfirmed", "Awaiting Docker verification before further adjustments")
		return false, nil
	}
	h.resolveIntent(work.ID, now)
	if now != target {
		if now == current {
			h.event(work.Name, "retry", "Docker kept the previous limits. Retrying after backoff.")
		}
		return false, nil
	}
	if writeErr != nil || len(res.Warnings) > 0 {
		h.event(work.Name, "verified", "Docker reported an error or warning. The requested limits were verified by inspection.")
	}
	return true, nil
}

func (c *Controller) apply(ctx context.Context, cli engine, id string, h *host, v *Workload, base Limits) error {
	if h.Policy.Mode != "hybrid" {
		return errors.New("automatic updates require hybrid mode")
	}
	ok, err := c.writeLimits(ctx, cli, id, h, *v, base)
	if err != nil {
		return err
	}
	if !ok {
		h.retry(v.ID)
		v.Reason = "Update not confirmed. Rechecking Docker before retry."
		return nil
	}
	v.Current = v.Proposed
	h.event(v.Name, "updated", fmt.Sprintf("%s · %.3f CPU · shares %d · RAM %d MiB · reservation %d MiB", v.Reason, float64(cpuLimit(v.Proposed))/nanoPerCPU, v.Proposed.CPUShares, v.Proposed.Memory>>20, v.Proposed.MemoryReservation>>20))
	return nil
}

func rollbackTarget(cp checkpoint, ceiling int64, healthy bool) (Limits, bool) {
	target := cp.Original
	// Never return to unlimited CPU. An explicit protection ceiling is the
	// recovery goal for a workload that was originally unlimited. If its
	// safe limit cannot be determined, leave the change pending.
	target.NanoCPUs, target.CPUQuota = cp.Applied.NanoCPUs, cp.Applied.CPUQuota
	target.CPUPeriod = cp.Applied.CPUPeriod
	current, goal := cpuLimit(cp.Applied), cp.recoveryCPU()
	deferred := current > 0 && goal == 0
	if current > 0 && goal > current {
		desired := cp.Applied
		desired.setCPU(goal)
		if healthy && ceiling > current {
			target.setCPU(min(goal, ceiling))
		}
		deferred = cpuLimit(target) < cpuLimit(desired)
	}
	target.Memory = cp.Applied.Memory
	target.MemorySwap = cp.Applied.MemorySwap
	if target.CPUShares == 0 && cp.Applied.CPUShares != 0 {
		target.CPUShares = 1024
	}
	if target.MemoryReservation == 0 && cp.Applied.MemoryReservation != 0 {
		target.MemoryReservation = minMemory
	}
	return target, deferred
}

// Rollback stops automatic updates first. Restore only the subset consistent
// with current allocations and the live policy. Deferred work is explicit,
// not silently retried after switching the host to Observe Only.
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
	snapshot, err := snapshotWorkloads(ctx, cli, info.ID)
	if err != nil {
		return err
	}
	_, budget, err := inventory(ctx, cli, h, snapshot, info, global, collector)
	if err != nil {
		return err
	}
	active := make([]candidate, 0, len(h.Changes))
	for _, item := range snapshot.items {
		cp, changed := h.Changes[item.ID]
		if !changed {
			continue
		}
		if item.State != "running" || infrastructure(item, collector) {
			h.event(cp.Name, "skipped", "Workload stopped or no longer eligible")
			continue
		}
		w, r := workload(item, h.Policy)
		cpu := budget.adopted[w.ID].MaxCPU
		if w.Managed {
			cpu, _, _ = runtimepolicy.Allocation(item.Labels)
		}
		active = append(active, candidate{Workload: w, rule: r, cpu: cpu})
	}
	prioritizeRecovery(active)
	for _, v := range active {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		id := v.ID
		current, ok := readLimits(ctx, cli, id)
		if ok {
			h.resolveIntent(id, current)
		}
		cp, changed := h.Changes[id]
		if !changed {
			continue
		}
		if !ok || current != cp.Applied {
			h.event(cp.Name, "skipped", "Workload unavailable or changed outside the controller")
			continue
		}
		maxCPU, _ := v.ceilings(info, global, h.Policy)
		age := time.Since(h.sample.At)
		healthy := h.sample.Pressure == "normal" && age >= -5*time.Second && age <= time.Duration(h.Policy.IntervalSeconds+15)*time.Second && unsupported(info) == ""
		target, deferred := rollbackTarget(cp, maxCPU, healthy)
		v.Current, v.Proposed = current, target
		if budget.limitRecovery(&v.Workload) {
			deferred = true
		}
		if v.Proposed != current {
			budget.reserveRecovery(v.Workload)
			done, err := c.writeLimits(ctx, cli, info.ID, h, v.Workload, cp.Original)
			if err != nil {
				return err
			}
			if !done {
				h.event(cp.Name, "rollback pending", "Could not confirm the requested limits. Retry rollback.")
				continue
			}
		}
		if deferred {
			h.event(cp.Name, "rollback pending", "CPU restoration requires a healthy sample and sufficient CPU budget. Retry rollback.")
			continue
		}
		delete(h.Changes, id)
		delete(h.retries, id)
		h.event(cp.Name, "rollback", "Restored eligible settings. Hard memory and protective CPU ceilings were retained.")
	}
	h.message = "Rollback switched the host to Observe Only."
	if len(h.Changes) > 0 {
		h.message += " Some settings are pending. Check History and retry rollback when safe."
	}
	return c.save(info.ID, h.saved)
}
