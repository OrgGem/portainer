package runtimepolicy

import (
	"maps"
	"time"

	"github.com/docker/docker/api/types/container"
)

// A stopped adopted container has no allocation label. In the gap before
// Docker starts the replacement, inventory can therefore forget the old
// reservation entirely. Keep its original CPU, including any protected
// baseline, until we know which container survived the recreate.
type recreateReservation struct {
	original Adopted
	cpu      int64
}

func (a *Admission) reservePredecessor(id string, inspected ...*container.HostConfig) {
	a.plan.predecessor = nil
	if a.gate == nil || id == "" {
		return
	}
	old, observed := a.gate.byContainer[id]
	total := int64(a.info.NCPU) * nano
	if len(inspected) == 1 && inspected[0] != nil {
		// Recreate may have fetched a newer configuration under the lock.
		// Never let the replacement rule shrink what a rollback may restart.
		live := a.inspectedCPU(inspected[0])
		if !observed {
			// A recently started original may not have appeared in the last
			// sample. Preserve the inspection before ApplyTo tightens it.
			old.CPU, old.Memory = live, inspected[0].Memory
		} else if live <= 0 {
			old.CPU = 0
		} else if old.CPU > 0 {
			old.CPU = max(old.CPU, live)
		}
	}
	cpu := old.CPU
	if cpu <= 0 {
		cpu = total // An unlimited predecessor leaves no spare capacity.
	}
	a.plan.predecessor = &recreateReservation{original: old, cpu: cpu}
}

// CommitReplacement accounts for the new container at Docker create. Publish
// a new plan so readers already listing Docker keep an immutable snapshot.
func (a *Admission) CommitReplacement(id string) {
	a.Commit()
	if a.published == nil || a.plan.containerID == "" || id == "" {
		return
	}
	registry.Lock()
	defer registry.Unlock()
	plans := registry.deployments[a.info.ID]
	next := *a.published
	next.replacementID = id
	delete(plans, a.published)
	a.published = &next
	plans[a.published] = struct{}{}
}

// CompleteReplacement is distinct from Commit. A successful Docker create
// commits RAM, but a subsequent network or start failure may still restart
// the old container. Call only after dismissing the rollback path.
func (a *Admission) CompleteReplacement() {
	a.replaced = a.published != nil && a.published.replacementID != ""
}

// A sample may have started during the gap and publish after Close. Track
// the outcome per daemon and original ID until a newer observation. All
// access, including the handoff from the deployment, is under registry.Lock.
type recreateOutcome struct {
	record   Recovery
	at       time.Time
	restored *Adopted
}

var recreateOutcomes = make(map[string]map[string]recreateOutcome)

func (a *Admission) finishRecreate() {
	if a.plan.predecessor == nil && !a.recoveryPending {
		return
	}
	id := a.info.ID
	g := registry.gates[id]
	if g == nil && !registry.observing[id] {
		return
	}
	if recreateOutcomes[id] == nil {
		recreateOutcomes[id] = make(map[string]recreateOutcome)
	}
	v := recreateOutcome{at: time.Now()}
	// A confirmed rollback still owes the old allocation to any sample
	// measured before the restart. It does not owe another identity check.
	if !a.restored || a.recoveryPending {
		v.record = a.recovery()
	}
	if a.recoveryPending && g != nil {
		g.pressure = "unavailable"
	}
	if g != nil && g.sampleAt.After(v.at) {
		// Do not let a small clock skew make the current gate look newer.
		v.at = g.sampleAt
	}
	if !a.replaced && a.plan.predecessor != nil {
		v.restored = &a.plan.predecessor.original
	}
	recreateOutcomes[id][a.plan.containerID] = v
	if g != nil {
		applyRecreateOutcomes(id, g)
	}
}

func applyRecreateOutcomes(id string, g *hostGate) {
	pending := recreateOutcomes[id]
	if len(pending) == 0 {
		return
	}
	// Old gate snapshots can still be in use by an admission. Never mutate
	// their maps in place.
	g.byContainer = maps.Clone(g.byContainer)
	for key, v := range pending {
		// A concurrent observation can list Docker while Recreate is still
		// active. Only a matched verification may release an uncertain outcome.
		if v.record.Reason != "" {
			if !g.HeldIDs[key] {
				g.pressure = "unavailable"
			}
			continue
		}
		if g.sampleAt.After(v.at) {
			delete(pending, key)
			continue
		}
		if v.restored == nil {
			// The new label is authoritative. The original cannot restart.
			delete(g.byContainer, key)
			continue
		}
		if g.byContainer == nil {
			g.byContainer = make(map[string]Adopted)
		}
		g.byContainer[key] = *v.restored
		if v.restored.CPU <= 0 || v.restored.Memory <= 0 {
			g.overBudget = true
		}
	}
	if len(pending) == 0 {
		delete(recreateOutcomes, id)
	}
}
