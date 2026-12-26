package runtimepolicy

import (
	"context"
	"errors"
	"time"
)

// GateContext binds a deployment to the same daemon and policy that supplied
// its sample. The callbacks never execute under the registry mutex.
type GateContext struct {
	Revision   int64
	ReadMemory func(context.Context) (int64, error) // uncached MemAvailable bytes
	Record     func(Recovery) error
}

// Recovery is written before the first destructive step, so even a Server
// restart cannot turn a renamed predecessor into an untracked running process.
type Recovery struct {
	OriginalID    string
	ReplacementID string
	Name          string
	WasRunning    bool
	Adopted       bool
	Reason        string
	At            time.Time
}

func (a *Admission) recovery() Recovery {
	r := Recovery{
		OriginalID: a.plan.containerID, Name: a.plan.name, At: time.Now().UTC(),
		WasRunning: a.wasRunning, Adopted: a.plan.predecessor != nil, Reason: a.recoveryReason,
	}
	if a.published != nil {
		r.ReplacementID = a.published.replacementID
	}
	if a.uncertainID != "" {
		r.ReplacementID = a.uncertainID
	}
	return r
}

// VerifyReplacement is called after releasing the daemon lock, immediately
// before stopping the predecessor and again before starting its successor.
func (a *Admission) VerifyReplacement() error {
	if a == nil || a.gate == nil {
		return nil
	}
	if err := a.validateReplacement(); err != nil || a.gate.Record == nil {
		return err
	}
	if err := a.gate.Record(a.recovery()); err != nil {
		return err
	}
	// Lock contention or a slow journal write may outlive the host sample.
	return a.validateReplacement()
}

func (a *Admission) validateReplacement() error {
	current := currentGate(a.info.ID)
	if current == nil || current.Revision != a.gate.Revision || current.policy.Mode != a.gate.policy.Mode {
		return errors.New("resource policy changed during recreation. Refresh the policy and retry")
	}
	if err := current.validate(); err != nil {
		return err
	}
	if current.policy.Mode == "hybrid" && current.pressure == "critical" {
		return errors.New("host pressure is critical. Retry after recovery")
	}
	return nil
}

// MarkRecoveryPending preserves both outcomes when the daemon has not
// conclusively reported which container can still run.
func (a *Admission) MarkRecoveryPending(replacementID, reason string) {
	if a == nil {
		return
	}
	a.recoveryPending = true
	a.recoveryReason = reason
	a.uncertainID = replacementID
}

// Replacing distinguishes an active operation from an unresolved one.
func (s DeploymentSnapshot) Replacing(id string) bool {
	for _, d := range s.plans {
		if id != "" && d.containerID == id {
			return true
		}
	}
	return false
}

// RecoveryRecords retains the original ID across the post-rollback sample,
// including operations which finished before the first journal write.
func RecoveryRecords(daemon string) map[string]Recovery {
	registry.Lock()
	defer registry.Unlock()
	records := map[string]Recovery{}
	for id, v := range recreateOutcomes[daemon] {
		if v.record.Name != "" && (v.restored != nil || v.record.Reason != "") {
			records[id] = v.record
		}
	}
	return records
}

// ReplacementRevision is keyed by both immutable IDs. It checks that a
// transfer belongs to the policy that approved the exact in-flight plan.
func ReplacementRevision(daemon, oldID, newID string) (int64, bool) {
	registry.Lock()
	defer registry.Unlock()
	for d := range registry.deployments[daemon] {
		if d.containerID == oldID && d.replacementID == newID {
			return d.revision, true
		}
	}
	return 0, false
}
