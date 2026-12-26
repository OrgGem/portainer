package adaptive

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

type MemoryReader func(context.Context, *portainer.Endpoint) (resourcemetrics.MemorySnapshot, error)

var errRecovery = errors.New("Recreate recovery pending")

// The policy owner is also the source of admission reads for daemon aliases.
// Do not retain clients, request contexts, or endpoint credentials in the gate.
func (c *Controller) gateContext(id string, h *host, total int64) runtimepolicy.GateContext {
	revision, owner := h.Revision, h.Owner
	meta := runtimepolicy.GateContext{Revision: revision, HeldIDs: h.heldIDs}
	if c.memory != nil {
		meta.ReadMemory = func(ctx context.Context) (int64, error) {
			ep, err := c.endpoint(owner)
			if err != nil || !runtimepolicy.Eligible(ep) {
				return 0, errors.New("resource policy endpoint unavailable")
			}
			m, err := c.memory(ctx, ep)
			if err != nil || m.Total <= 0 || m.Available < 0 || m.Available > m.Total || m.Total < total-total/20 || m.Total > total+total/20 {
				return 0, errors.New("cannot verify host memory")
			}
			return m.Available, nil
		}
	}
	meta.Record = func(r runtimepolicy.Recovery) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		pending := r.Reason != ""
		if !pending && (h.Revision != revision || h.Owner != owner || !enforcing(h.Policy) || h.needsSave) {
			return errors.New("resource policy changed during recreation. Refresh and retry")
		}
		if previous, ok := h.Recoveries[r.OriginalID]; ok && previous.Operation != r.Operation {
			return errors.New("a prior Recreate is waiting for verification")
		}
		records := maps.Clone(h.Recoveries)
		if records == nil {
			records = make(map[string]runtimepolicy.Recovery)
		}
		records[r.OriginalID] = r
		next := h.saved
		next.Recoveries = records
		if pending {
			h.event(r.Name, "recovery pending", r.Reason)
			next.History = h.History
		}
		if err := c.save(id, next); err != nil {
			if pending {
				h.Recoveries = records
				h.needsSave = true
			}
			return errors.New("cannot persist the recreation recovery record")
		}
		h.Recoveries = records
		return nil
	}
	// Unlink a completed transaction before returning to the caller. Do
	// not use a later inventory to infer the result from a subsequent exit.
	meta.Settle = func(r runtimepolicy.Recovery) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		if previous, ok := h.Recoveries[r.OriginalID]; !ok || previous != r {
			return errors.New("recreate journal changed")
		}
		next := h.saved
		next.Recoveries = maps.Clone(h.Recoveries)
		delete(next.Recoveries, r.OriginalID)
		if err := c.save(id, next); err != nil {
			return err
		}
		h.Recoveries = next.Recoveries
		return nil
	}
	return meta
}

func (h *host) recoveryStatus(daemon string) []RecoveryStatus {
	records := runtimepolicy.RecoveryRecords(daemon)
	maps.Copy(records, h.Recoveries)
	result := make([]RecoveryStatus, 0, len(records))
	if len(records) == 0 {
		return result
	}
	active := runtimepolicy.SnapshotDeployments(daemon)
	for _, id := range slices.Sorted(maps.Keys(records)) {
		r := records[id]
		if r.Reason == "" && active.Replacing(id) {
			continue
		}
		reason := r.Reason
		if reason == "" {
			reason = "Waiting for Docker to confirm the previous container identity"
		}
		result = append(result, RecoveryStatus{Name: r.Name, OriginalID: id, ReplacementID: r.ReplacementID, Reason: reason, BlocksAdmissions: enforcing(h.Policy) && !h.heldIDs[id]})
	}
	return result
}

// Resolve only from an inventory begun after the receipt. Its time is
// independent of the cached pressure sample. Never mutate Docker here.
func checkRecoveries(h *host, daemon string, snapshot workloadSnapshot, at time.Time) error {
	h.heldIDs, h.heldMiB = nil, 0
	volatile := runtimepolicy.RecoveryRecords(daemon)
	pending := maps.Clone(volatile)
	maps.Copy(pending, h.Recoveries)
	if len(pending) == 0 {
		return nil
	}
	items := make(map[string]container.Summary, len(snapshot.items))
	names := make(map[string]string, len(snapshot.items))
	for _, item := range snapshot.items {
		items[item.ID] = item
		if len(item.Names) > 0 {
			names[strings.TrimPrefix(item.Names[0], "/")] = item.ID
		}
	}
	checks := maxInspect
	inspect := func(id string) (container.InspectResponse, error) {
		if checks <= 0 || snapshot.inspect == nil {
			return container.InspectResponse{}, errRecovery
		}
		checks--
		return snapshot.inspect(id)
	}
	held := map[string]bool{}
	var heldMiB int64
	var unresolved error
	for _, id := range slices.Sorted(maps.Keys(pending)) {
		r := pending[id]
		if snapshot.deployments.Replacing(id) {
			continue
		}
		if !at.After(r.At) {
			unresolved = fmt.Errorf("%w for %s. Waiting for a fresh Docker inventory", errRecovery, r.Name)
			continue
		}
		old, exists := items[id]
		replacement, other := items[r.ReplacementID]
		if exists {
			if r.CleanupPending && other && names[r.Name] == r.ReplacementID && names[r.Name+"-old"] == id && old.State == "exited" && replacement.State == "running" {
				// Both immutable labels are charged by inventory, even for
				// the stopped ID. Hold both RAM ceilings against MemAvailable
				// as well. With no finite proof, leave the host gate closed.
				memory, ok := snapshot.cleanupCost(old, replacement, inspect)
				if ok && memory <= snapshot.info.MemTotal>>20-heldMiB {
					held[id], held[r.ReplacementID] = true, true
					heldMiB += memory
					continue
				}
			}
			if r.Adopted && enforcing(h.Policy) && old.State == "running" && !h.Policy.RuleFor(r.Name, old.Labels["com.docker.compose.project"], old.Labels["com.docker.compose.service"]).Adopt {
				unresolved = fmt.Errorf("%w for %s. Restore the adoption rule for the original container before resuming", errRecovery, r.Name)
				continue
			}
			if names[r.Name] != id || other || r.WasRunning && old.State != "running" {
				unresolved = fmt.Errorf("%w for %s (%s). Check both container IDs, restore the original name or finish removing the old container", errRecovery, r.Name, id[:min(12, len(id))])
				continue
			}
			if r.StopPending || r.OriginalNetworks != "" {
				// Docker continues Stop even after a client disconnect.
				// Seeing the same process running cannot confirm rollback.
				item, err := inspect(id)
				if err != nil || !matchesContainer(item, id, "/"+r.Name, r.WasRunning) || !r.NetworksRestored(item.NetworkSettings) {
					unresolved = fmt.Errorf("%w for %s. Verify the original container state and network attachments", errRecovery, r.Name)
					continue
				}
				if r.StopPending && !restarted(r, item.State.StartedAt) {
					unresolved = fmt.Errorf("%w for %s. Confirm that the previous stop completed and restart the original when safe", errRecovery, r.Name)
					continue
				}
			}
		} else if other {
			owner := h.Owner
			if r.EndpointID > 0 {
				owner = portainer.EndpointID(r.EndpointID)
			}
			item, err := inspect(r.ReplacementID)
			if replacement.State != "running" || names[r.Name] != r.ReplacementID || err != nil ||
				!matchesContainer(item, r.ReplacementID, "/"+r.Name, true) ||
				snapshot.handoff != nil && snapshot.handoff(owner, id, r.ReplacementID) != nil {
				unresolved = fmt.Errorf("%w for %s. Verify the replacement and its resource links", errRecovery, r.Name)
				continue
			}
		}
		if receipt, ok := volatile[id]; ok && receipt.Operation == r.Operation {
			runtimepolicy.AcknowledgeRecovery(daemon, receipt)
		}
		delete(h.Recoveries, id)
		if r.Reason != "" {
			h.event(r.Name, "recovered", "Verified the container identity in a new Docker inventory.")
		}
	}
	if unresolved == nil {
		h.heldIDs, h.heldMiB = held, heldMiB
	}
	return unresolved
}

func matchesContainer(item container.InspectResponse, id, name string, wantRunning bool) bool {
	return item.ContainerJSONBase != nil && item.ID == id && item.Name == name &&
		item.State != nil && !item.State.Dead && !item.State.Restarting && !item.State.Paused && item.State.Running == wantRunning
}

func restarted(r runtimepolicy.Recovery, now string) bool {
	before := r.StoppingSince
	if before == "" && !r.At.IsZero() {
		// Without the pre-Stop timestamp, require a process demonstrably
		// newer than the pending receipt. A running flag alone is unsafe.
		before = r.At.Format(time.RFC3339Nano)
	}
	prev, err := time.Parse(time.RFC3339Nano, before)
	next, nextErr := time.Parse(time.RFC3339Nano, now)
	return err == nil && nextErr == nil && next.After(prev)
}

// Only narrow a cleanup hold if both identities, names, states and
// effective ceilings agree with the immutable reservations. A failed or
// conflicting read never releases host capacity.
func (s workloadSnapshot) cleanupCost(old, replacement container.Summary, inspect func(string) (container.InspectResponse, error)) (int64, bool) {
	var total int64
	for _, item := range []container.Summary{old, replacement} {
		cpu, mem, err := runtimepolicy.ReadAllocation(item, s.info)
		if err != nil || cpu <= 0 || mem <= 0 {
			return 0, false
		}
		data, err := inspect(item.ID)
		if err != nil || len(item.Names) == 0 ||
			!matchesContainer(data, item.ID, item.Names[0], item.ID == replacement.ID) ||
			data.HostConfig == nil || data.Config == nil || data.Config.Labels[runtimepolicy.Label] != item.Labels[runtimepolicy.Label] {
			return 0, false
		}
		limits := LimitsFrom(data.HostConfig)
		actual, err := runtimepolicy.CPUCeiling(limits.NanoCPUs, limits.CPUQuota, limits.CPUPeriod)
		if err != nil || actual <= 0 || actual > cpu || limits.Memory <= 0 || limits.Memory > mem {
			return 0, false
		}
		total += toMiB(mem)
	}
	return total, true
}

// The final pre-Start check records both IDs while holding h.mu. Until
// Close, defer enforcing changes that could invalidate this authorization.
func (h *host) startingReplacement(daemon string) bool {
	if len(h.Recoveries) == 0 {
		return false
	}
	pending := runtimepolicy.SnapshotDeployments(daemon)
	for id, r := range h.Recoveries {
		if r.ReplacementID != "" && pending.Replacing(id) {
			return true
		}
	}
	return false
}
