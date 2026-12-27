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
	meta := runtimepolicy.GateContext{Revision: revision}
	if c.memory != nil {
		// A fresh read can reduce the planning balance, but cannot spend
		// the amount set aside for an unresolved workload.
		reserved := h.heldMiB << 20
		meta.ReadMemory = func(ctx context.Context) (int64, error) {
			ep, err := c.endpoint(owner)
			if err != nil || !runtimepolicy.Eligible(ep) {
				return 0, errors.New("resource policy endpoint unavailable")
			}
			m, err := c.memory(ctx, ep)
			if err != nil || m.Total <= 0 || m.Available < 0 || m.Available > m.Total || m.Total < total-total/20 || m.Total > total+total/20 {
				return 0, errors.New("cannot verify host memory")
			}
			return max(0, m.Available-reserved), nil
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
		result = append(result, RecoveryStatus{
			Name: r.Name, OriginalID: id, ReplacementID: r.ReplacementID, Reason: reason,
			StopPending: r.StopPending, HandoffPending: r.HandoffPending, BlocksAdmissions: enforcing(h.Policy) && !h.heldIDs[id],
		})
	}
	return result
}

// Resolve only from an inventory begun after the receipt. Its time is
// independent of the cached pressure sample. Never mutate Docker here.
func (snapshot *workloadSnapshot) checkRecoveries(h *host, daemon string, at time.Time) error {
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
	inspect := func(r runtimepolicy.Recovery, id string) (container.InspectResponse, error) {
		if checks <= 0 || snapshot.inspect == nil {
			return container.InspectResponse{}, errRecovery
		}
		checks--
		return snapshot.inspectRecovery(r, id)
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
		if receipt, ok := volatile[id]; r.OriginalID != id || ok && receipt.Operation != r.Operation {
			unresolved = fmt.Errorf("%w for %s. Recovery records do not match", errRecovery, r.Name)
			continue
		}
		old, exists := items[id]
		replacement, other := items[r.ReplacementID]
		transfer := false
		switch {
		case exists && other:
			if (!r.CleanupPending && !r.HandoffPending) || id == r.ReplacementID ||
				names[r.Name] != r.ReplacementID || names[r.Name+"-old"] != id ||
				old.State != "exited" || replacement.State != "running" {
				unresolved = fmt.Errorf("%w for %s. Check both container IDs and running states", errRecovery, r.Name)
				continue
			}
			previous, oldErr := inspect(r, id)
			next, newErr := inspect(r, r.ReplacementID)
			if oldErr != nil || newErr != nil || !matchesContainer(previous, id, "/"+r.Name+"-old", false) ||
				!matchesContainer(next, r.ReplacementID, "/"+r.Name, true) {
				unresolved = fmt.Errorf("%w for %s. Cannot verify both container identities and replacement networks", errRecovery, r.Name)
				continue
			}
			oldMiB, newMiB := snapshot.reservedMiB(old, previous), snapshot.reservedMiB(replacement, next)
			if oldMiB == 0 || newMiB == 0 || oldMiB+newMiB > snapshot.info.MemTotal>>20-heldMiB {
				unresolved = fmt.Errorf("%w for %s. Cannot confirm finite allocations for both IDs", errRecovery, r.Name)
				continue
			}
			if r.HandoffPending && !snapshot.linkPair(h, r) {
				unresolved = fmt.Errorf("%w for %s. Verify the replacement and its resource links", errRecovery, r.Name)
				continue
			}
			held[id], held[r.ReplacementID] = true, true
			heldMiB += oldMiB + newMiB
			continue
		case exists:
			if names[r.Name] != id {
				unresolved = fmt.Errorf("%w for %s (%s). Check both container IDs and restore the original name", errRecovery, r.Name, id[:min(12, len(id))])
				continue
			}
			if r.Adopted && enforcing(h.Policy) && old.State == "running" && !h.Policy.RuleFor(r.Name, old.Labels["com.docker.compose.project"], old.Labels["com.docker.compose.service"]).Adopt {
				unresolved = fmt.Errorf("%w for %s. Restore the adoption rule for the original container before resuming", errRecovery, r.Name)
				continue
			}
			// A restored original may legitimately be unlabelled. When
			// managed, its allocation must still cover the actual limits,
			// even after a new process proves an unknown Stop has finished.
			_, managed := old.Labels[runtimepolicy.Label]
			if managed || r.Adopted || r.StopPending || r.OriginalNetworks != "" || r.WasRunning && old.State != "running" {
				item, err := inspect(r, id)
				if err != nil || !matchesOriginal(old, item, r) {
					unresolved = fmt.Errorf("%w for %s. Verify the original container state and network attachments", errRecovery, r.Name)
					continue
				}
				memory := snapshot.reservedMiB(old, item)
				if managed && memory == 0 {
					unresolved = fmt.Errorf("%w for %s. Verify the original CPU and memory limits against the allocation", errRecovery, r.Name)
					continue
				}
				if old.State != "running" && r.WasRunning || r.StopPending && !r.ProcessRestarted(item.State.StartedAt) {
					// Do not acknowledge the receipt. A Stop can still complete
					// after a timeout. Hold the full immutable allocation even
					// while the workload is stopped or repeatedly restarting.
					if r.Adopted || memory == 0 || memory > snapshot.info.MemTotal>>20-heldMiB {
						unresolved = fmt.Errorf("%w for %s. Cannot confirm a bounded original workload. Verify the previous stop and restart when safe", errRecovery, r.Name)
						continue
					}
					held[id] = true
					heldMiB += memory
					continue
				}
			}
		case other:
			item, err := inspect(r, r.ReplacementID)
			if replacement.State != "running" || names[r.Name] != r.ReplacementID || err != nil ||
				!matchesContainer(item, r.ReplacementID, "/"+r.Name, true) || snapshot.reservedMiB(replacement, item) == 0 {
				unresolved = fmt.Errorf("%w for %s. Verify the replacement identity, networks and CPU and memory allocation", errRecovery, r.Name)
				continue
			}
			transfer = !r.CleanupPending || r.HandoffPending
		}
		snapshot.resolved = append(snapshot.resolved, recoverySettlement{
			record: r, receipt: volatile[id], transfer: transfer,
		})
	}
	if unresolved == nil {
		h.heldIDs, h.heldMiB = held, heldMiB
	}
	return unresolved
}

type recoverySettlement struct {
	record, receipt runtimepolicy.Recovery
	transfer        bool
}

// A planner write may observe another generation or an allocation change
// even after two good reads. Keep both journal copies intact until the
// entire cycle succeeds, including the final durable write.
func (c *Controller) finishRecoveries(daemon string, h *host, snapshot workloadSnapshot) error {
	if len(snapshot.resolved) == 0 {
		return nil
	}
	next := h.saved
	next.Recoveries = maps.Clone(h.Recoveries)
	for _, result := range snapshot.resolved {
		r := result.record
		if result.transfer && !snapshot.transfer(h.Owner, r) {
			return fmt.Errorf("%w for %s. Verify the replacement and its resource links", errRecovery, r.Name)
		}
		delete(next.Recoveries, r.OriginalID)
	}
	if len(next.Recoveries) != len(h.Recoveries) {
		if err := c.save(daemon, next); err != nil {
			return fmt.Errorf("%w. Cannot save the verified recovery", errRecovery)
		}
		h.Recoveries = next.Recoveries
	}
	for _, result := range snapshot.resolved {
		if result.receipt.OriginalID != "" {
			runtimepolicy.AcknowledgeRecovery(daemon, result.receipt)
		}
		if r := result.record; r.Reason != "" {
			h.event(r.Name, "recovered", "Verified the container identity in a new Docker inventory.")
		}
	}
	return nil
}

// Read the running workload for the planner before settling a recovery.
// An inconsistent second observation must keep the receipt and the entire
// host on hold. Retain only confirmed limits for this inventory, never the
// Inspect response (which may contain secrets).
func (s workloadSnapshot) inspectRecovery(r runtimepolicy.Recovery, id string) (container.InspectResponse, error) {
	first, err := s.inspect(id)
	if err != nil || first.ContainerJSONBase == nil || first.State == nil || !first.State.Running || first.State.Restarting {
		return first, err
	}
	if !matchesContainer(first, id, "/"+r.Name, true) || !running(first) || first.Config == nil ||
		!r.NetworksRestored(first.NetworkSettings) {
		return container.InspectResponse{}, errRecovery
	}
	limits := LimitsFrom(first.HostConfig)
	next, err := s.inspect(id)
	if err != nil || !matchesContainer(next, id, first.Name, true) || !running(next) || next.Config == nil ||
		!r.NetworksRestored(next.NetworkSettings) ||
		first.State.StartedAt != next.State.StartedAt || first.State.Pid != next.State.Pid || first.RestartCount != next.RestartCount ||
		first.Config.Labels[runtimepolicy.Label] != next.Config.Labels[runtimepolicy.Label] || limits != LimitsFrom(next.HostConfig) {
		return container.InspectResponse{}, errRecovery
	}
	if s.confirmed != nil {
		s.confirmed[id] = observation(next, r.OriginalNetworks)
	}
	return next, nil
}

func matchesContainer(item container.InspectResponse, id, name string, wantRunning bool) bool {
	state := "exited"
	if wantRunning {
		state = "running"
	}
	return item.ContainerJSONBase != nil && item.ID == id && item.Name == name &&
		item.State != nil && !item.State.Dead && !item.State.Restarting && !item.State.Paused && item.State.Running == wantRunning &&
		(item.State.Status == "" || item.State.Status == state)
}

// A restarting container can be accounted for without being considered
// restored. Require the same state in List and Inspect, including the flags.
func matchesOriginal(old container.Summary, item container.InspectResponse, r runtimepolicy.Recovery) bool {
	if item.ContainerJSONBase == nil || item.ID != r.OriginalID || item.Name != "/"+r.Name ||
		item.State == nil || item.State.Paused || item.State.Dead || !r.NetworksRestored(item.NetworkSettings) ||
		item.State.Status != "" && item.State.Status != old.State {
		return false
	}
	switch old.State {
	case "running":
		return r.WasRunning && item.State.Running && !item.State.Restarting
	case "restarting":
		return r.WasRunning && item.State.Restarting && item.State.Running
	case "exited", "created":
		return !item.State.Restarting && !item.State.Running
	}
	return false
}

// Persist a verified transfer separately from cleanup. A datastore error
// leaves HandoffPending set so that the next fresh inventory can retry.
func (s workloadSnapshot) linkPair(h *host, r runtimepolicy.Recovery) bool {
	if !s.transfer(h.Owner, r) {
		return false
	}
	r.HandoffPending, r.CleanupPending = false, true
	r.Reason = "Resource links transferred. Verify the replacement before removing the stopped original"
	if h.Recoveries == nil {
		h.Recoveries = make(map[string]runtimepolicy.Recovery)
	}
	h.Recoveries[r.OriginalID] = r
	h.event(r.Name, "linked", r.Reason)
	return true
}

func (s workloadSnapshot) transfer(owner portainer.EndpointID, r runtimepolicy.Recovery) bool {
	if r.EndpointID > 0 {
		owner = portainer.EndpointID(r.EndpointID)
	}
	return s.handoff != nil && s.handoff(owner, r.OriginalID, r.ReplacementID) == nil
}

// Inventory charges every immutable allocation, including stopped IDs. Its
// full RAM amount must also fit within the free-memory hold. Zero means that
// labels or effective limits cannot prove safe isolation from other workloads.
func (s workloadSnapshot) reservedMiB(item container.Summary, data container.InspectResponse) int64 {
	cpu, mem, err := runtimepolicy.ReadAllocation(item, s.info)
	if err != nil || cpu <= 0 || mem <= 0 || data.HostConfig == nil || data.Config == nil ||
		data.Config.Labels[runtimepolicy.Label] != item.Labels[runtimepolicy.Label] {
		return 0
	}
	if !fitsAllocation(LimitsFrom(data.HostConfig), cpu, mem) {
		return 0
	}
	return toMiB(mem)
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
