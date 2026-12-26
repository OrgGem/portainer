package adaptive

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
	return meta
}

// Resolve a recorded handoff only from a full, subsequent inventory. A fresh
// timestamp alone cannot prove that the original is gone or counted again.
// Never start or remove a container from the sampling loop.
func checkRecoveries(h *host, daemon string, snapshot workloadSnapshot, at time.Time) error {
	pending := runtimepolicy.RecoveryRecords(daemon)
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
	for id, r := range pending {
		if snapshot.deployments.Replacing(id) {
			continue
		}
		if !at.After(r.At) {
			return fmt.Errorf("%w for %s. Waiting for a fresh Docker inventory", errRecovery, r.Name)
		}
		old, exists := items[id]
		if exists {
			_, other := items[r.ReplacementID]
			if r.Adopted && enforcing(h.Policy) && old.State == "running" &&
				!h.Policy.RuleFor(r.Name, old.Labels["com.docker.compose.project"], old.Labels["com.docker.compose.service"]).Adopt {
				return fmt.Errorf("%w for %s. Restore the adoption rule for the original container before resuming", errRecovery, r.Name)
			}
			if names[r.Name] != id || other || (r.WasRunning && old.State != "running") {
				return fmt.Errorf("%w for %s (%s). Check both container IDs, restore the original name or finish removing the old container", errRecovery, r.Name, id[:min(12, len(id))])
			}
		}
		// The same inventory will charge the original by name/label or see its removal.
		if _, ok := h.Recoveries[id]; ok {
			delete(h.Recoveries, id)
			if r.Reason != "" {
				h.event(r.Name, "recovered", "Verified the container identity in a new Docker inventory.")
			}
		}
	}
	return nil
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
