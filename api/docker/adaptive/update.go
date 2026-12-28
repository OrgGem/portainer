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
	cpuConfirmed := !cp.Applied.sameCPU(*cp.Pending) && current.sameCPU(*cp.Pending)
	switch {
	case current == *cp.Pending || cpuConfirmed:
		// Docker may have applied the throttle before an unrelated memory
		// or shares edit. Confirm only an exact CPU match. Preserve the
		// inspected fields and require explicit rollback for mixed changes.
		if current != *cp.Pending {
			cp.CPUOnly = true
			h.event(cp.Name, "verified", "CPU adjustment confirmed. Other limits changed outside the controller. Rollback will preserve those edits.")
		}
		cp.Applied = current
		cp.At = time.Now().UTC()
		delete(h.retries, id)
	case current == cp.Applied:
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

// Use the same process, label and bindings as the planning inspection.
// The intended resource update is the only allowed change.
func (identity processIdentity) read(ctx context.Context, cli engine, id string) (Limits, bool) {
	item, err := cli.ContainerInspect(ctx, id)
	r := runtimepolicy.Recovery{OriginalNetworks: identity.networks}
	if err != nil || !running(item) || item.ID != id || !r.NetworksRestored(item.NetworkSettings) {
		return Limits{}, false
	}
	got := observation(item, identity.networks)
	return got.limits, got.process == identity
}

// Persist intent without claiming it was applied. Inspect even after an
// error response, since a lost reply can follow a successful Docker write.
func (c *Controller) writeLimits(ctx context.Context, cli engine, daemon string, h *host, work Workload, base Limits, identity processIdentity) (bool, error) {
	cfg, err := UpdateFor(work.Current, work.Proposed)
	if err != nil {
		h.event(work.Name, "skipped", err.Error())
		return false, nil
	}
	current, ok := identity.read(ctx, cli, work.ID)
	if !ok || current != work.Current {
		h.event(work.Name, "skipped", "Workload changed before update")
		return false, h.unverifiedUpdate(work.ID)
	}
	old, hasOld := h.Changes[work.ID]
	cp := old
	if !hasOld {
		cp = checkpoint{Name: work.Name, Original: base, Applied: current}
	} else if current != cp.Applied {
		// An explicit CPU-only rollback can itself be interrupted. Its
		// retry must not restore original shares or memory reservations.
		cp.CPUOnly = true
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
	now, confirmed := identity.read(ctx, cli, work.ID)
	if !confirmed {
		h.event(work.Name, "unconfirmed", "Awaiting Docker verification before further adjustments")
		return false, h.unverifiedUpdate(work.ID)
	}
	h.resolveIntent(work.ID, now)
	if now != target {
		if now == current {
			h.event(work.Name, "retry", "Docker kept the previous limits. Retrying after backoff.")
			return false, nil
		}
		return false, h.unverifiedUpdate(work.ID)
	}
	if writeErr != nil || len(res.Warnings) > 0 {
		h.event(work.Name, "verified", "Docker reported an error or warning. The requested limits were verified by inspection.")
	}
	return true, nil
}

func (h *host) unverifiedUpdate(id string) error {
	h.markManaged(id, unknownLimit)
	if enforcing(h.Policy) {
		h.retry(id)
	}
	return fmt.Errorf("%w for %.12s", errUnverifiedLimits, id)
}

func (c *Controller) apply(ctx context.Context, cli engine, id string, h *host, v *candidate, base Limits) error {
	if h.Policy.Mode != "hybrid" {
		return errors.New("automatic updates require hybrid mode")
	}
	ok, err := c.writeLimits(ctx, cli, id, h, v.Workload, base, v.process)
	if err != nil {
		return err
	}
	if !ok {
		h.retry(v.ID)
		v.Reason = "Update not confirmed. Rechecking Docker before retry."
		return nil
	}
	h.auditLimits(id, "container.limits.update", v.Workload)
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
	collector, err := c.collector(h.Owner, info.ID)
	if err != nil {
		return err
	}
	snapshot, err := c.snapshotWorkloads(ctx, cli, h, info)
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
		if runtimepolicy.IsQuarantined(info.ID, item.ID) {
			h.event(cp.Name, "rollback pending", "Release the memory quarantine before retrying rollback.")
			continue
		}
		if h.heldIDs[item.ID] {
			h.event(cp.Name, "rollback pending", "Recreate verification is pending for this workload. Retry rollback after recovery.")
			continue
		}
		if snapshot.deployments.Covers(item) {
			h.event(cp.Name, "rollback pending", "Deployment in progress. Retry rollback after the next sample.")
			continue
		}
		if item.State != "running" || infrastructure(item, collector) {
			h.event(cp.Name, "skipped", "Workload stopped or no longer eligible")
			continue
		}
		w, r := workload(item, h.Policy)
		cpu := budget.adopted[w.ID].MaxCPU
		var memory int64
		if w.Managed {
			cpu, memory, _ = runtimepolicy.Allocation(item.Labels)
		}
		active = append(active, candidate{Workload: w, rule: r, cpu: cpu, mem: memory})
	}
	prioritizeRecovery(active)
	// Observe Only permits deployments without a budget. Do not use a
	// measurement that could have caught an old replica temporarily stopped.
	canRecover := unsupported(info) == "" && !runtimepolicy.WaitingForDeployments(info.ID, h.sample.At)
	for _, v := range active {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		id := v.ID
		observed, ok := snapshot.observeCandidate(v, h.managed[id])
		if !ok {
			return h.unverifiedUpdate(id)
		}
		current := observed.limits
		if v.Managed && !fitsAllocation(current, v.cpu, v.mem) {
			return h.unverifiedUpdate(id)
		}
		h.resolveIntent(id, current)
		cp, changed := h.Changes[id]
		if !changed {
			continue
		}
		if !current.sameCPU(cp.Applied) {
			h.event(cp.Name, "skipped", "Workload unavailable or changed outside the controller")
			continue
		}
		maxCPU, _ := v.ceilings(info, global, h.Policy)
		target, deferred := rollbackTarget(cp, maxCPU, canRecover && h.healthyForRecovery())
		cpuOnly := cp.CPUOnly || current != cp.Applied
		if cpuOnly {
			// Roll back only the verified CPU throttle. Recheck the entire
			// configuration immediately before writing, as for any update.
			target.CPUShares = current.CPUShares
			target.Memory, target.MemorySwap = current.Memory, current.MemorySwap
			target.MemoryReservation = current.MemoryReservation
		}
		v.Current, v.Proposed = current, target
		reason := "CPU restoration requires a healthy sample and sufficient CPU budget. Retry rollback."
		if budget.limitRecovery(&v.Workload) {
			reason = budget.recoveryReason(v.Managed) + " Retry rollback after a fresh measurement."
			deferred = true
		}
		if v.Proposed != current {
			budget.reserveRecovery(v.Workload)
			done, err := c.writeLimits(ctx, cli, info.ID, h, v.Workload, cp.Original, observed.process)
			if err != nil {
				return err
			}
			if !done {
				h.event(cp.Name, "rollback pending", "Could not confirm the requested limits. Retry rollback.")
				continue
			}
			h.auditLimits(info.ID, "container.limits.rollback", v.Workload)
		}
		if deferred {
			h.event(cp.Name, "rollback pending", reason)
			continue
		}
		delete(h.Changes, id)
		delete(h.retries, id)
		if cpuOnly {
			h.event(cp.Name, "rollback", "Restored eligible CPU limits. Memory and CPU shares were preserved.")
		} else {
			h.event(cp.Name, "rollback", "Restored eligible settings. Hard memory and protective CPU ceilings were retained.")
		}
	}
	if err := c.finishRecoveries(info.ID, h, snapshot); err != nil {
		return err
	}
	h.RollbackPending = len(h.Changes) > 0
	h.message = "Rollback switched the host to Observe Only."
	if len(h.Changes) > 0 {
		h.message += " Some settings are pending. Check History and retry rollback when safe."
	}
	return c.save(info.ID, h.saved)
}
