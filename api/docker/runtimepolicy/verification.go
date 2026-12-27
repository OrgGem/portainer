package runtimepolicy

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
)

// GateContext binds a deployment to the same daemon and policy that supplied
// its sample. The callbacks never execute under the registry mutex.
type GateContext struct {
	Revision   int64
	held       map[string]heldWorkload
	ReadMemory func(context.Context) (int64, error) // uncached MemAvailable bytes
	Record     func(Recovery) error
	Settle     func(Recovery) error // remove only the matching durable journal entry
}

// Keep a compact copy. The sampler can release a host-wide hold only
// while the identities and allocations backing that decision still match.
type heldWorkload struct {
	name, state, allocation string
}

func heldSummary(item container.Summary) heldWorkload {
	if len(item.Names) == 0 {
		return heldWorkload{}
	}
	return heldWorkload{item.Names[0], item.State, item.Labels[Label]}
}

// CaptureHolds takes the verified list from the sampler. Never retain the
// Docker list itself or unrelated labels in a published gate.
func (g *GateContext) CaptureHolds(ids map[string]bool, items []container.Summary) {
	if len(ids) == 0 {
		return
	}
	g.held = make(map[string]heldWorkload, len(ids))
	for id := range ids {
		g.held[id] = heldWorkload{}
	}
	for _, item := range items {
		if ids[item.ID] {
			g.held[item.ID] = heldSummary(item)
		}
	}
}

func (g *GateContext) holds(id string) bool {
	_, ok := g.held[id]
	return ok
}

func (g *GateContext) holdsMatch(items []container.Summary) bool {
	if len(g.held) == 0 {
		return true
	}
	remaining := maps.Clone(g.held)
	for _, item := range items {
		if expected, ok := g.held[item.ID]; ok {
			if _, unseen := remaining[item.ID]; !unseen || expected.name == "" || expected.allocation == "" || heldSummary(item) != expected {
				return false
			}
			delete(remaining, item.ID)
		}
	}
	return len(remaining) == 0
}

// Recovery is written before the first destructive step, so even a Server
// restart cannot turn a renamed predecessor into an untracked running process.
type Recovery struct {
	EndpointID       portainer.EndpointID
	OriginalNetworks string
	Operation        string
	OriginalID       string
	ReplacementID    string
	Name             string
	WasRunning       bool
	Adopted          bool
	Reason           string
	CleanupPending   bool
	HandoffPending   bool
	StopPending      bool
	StoppingSince    string
	At               time.Time
}

// SetRecreateEndpoint remembers the initiating alias, which can differ
// from the endpoint that monitors this daemon.
func (a *Admission) SetRecreateEndpoint(id portainer.EndpointID) {
	if a != nil {
		a.endpointID = id
	}
}

func (a *Admission) SetOriginalNetworks(settings *container.NetworkSettings) {
	if a != nil {
		a.originalNetworks = NetworkBindings(settings)
	}
}

// NetworkBindings retains only the expected name-to-ID bindings. The canonical
// encoding keeps journal receipts and deferred link transfers comparable.
func NetworkBindings(settings *container.NetworkSettings) string {
	if settings == nil || len(settings.Networks) == 0 {
		return ""
	}
	expected := make(map[string]string, len(settings.Networks))
	for name, endpoint := range settings.Networks {
		if endpoint != nil {
			expected[name] = endpoint.NetworkID
		}
	}
	encoded, _ := json.Marshal(expected)
	return string(encoded)
}

// NetworksRestored requires every original attachment by ID. Additional
// operator-provided networks do not invalidate the restored bindings.
func (r Recovery) NetworksRestored(settings *container.NetworkSettings) bool {
	if r.OriginalNetworks == "" {
		return true
	}
	var expected map[string]string
	if settings == nil || json.Unmarshal([]byte(r.OriginalNetworks), &expected) != nil || len(expected) == 0 {
		return false
	}
	for key, id := range expected {
		if v := settings.Networks[key]; v == nil || v.NetworkID != id || id == "" {
			return false
		}
	}
	return true
}

func (a *Admission) recovery() Recovery {
	r := Recovery{OriginalNetworks: a.originalNetworks, EndpointID: a.endpointID, Operation: a.operation,
		OriginalID: a.plan.containerID, Name: a.plan.name, At: time.Now().UTC(),
		CleanupPending: a.cleanupPending, HandoffPending: a.handoffPending, StopPending: a.stopPending, StoppingSince: a.stoppingSince,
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

// VerifyBeforeStop records the original process before Docker can accept
// Stop. A Server restart can otherwise hide a Stop that is still in flight.
func (a *Admission) VerifyBeforeStop(startedAt string) error {
	err := a.verifyAndRecordReplacement(true, startedAt)
	if err != nil {
		// No Stop request was sent. Keep the original allocation, but do
		// not make a later independent exit look like a failed rollback.
		a.CompleteRestore()
	}
	return err
}

// VerifyStopReady checks the host again after the final Docker read but
// before dispatching Stop. The durable pre-Stop intent is already recorded.
func (a *Admission) VerifyStopReady() error {
	if a == nil || a.gate == nil {
		return nil
	}
	if err := a.validateReplacement(); err != nil {
		a.CompleteRestore()
		return err
	}
	return nil
}

// VerifyReplacement checks the handoff again before starting the new ID.
func (a *Admission) VerifyReplacement() error {
	return a.verifyAndRecordReplacement(false, "")
}

func (a *Admission) verifyAndRecordReplacement(beforeStop bool, startedAt string) error {
	if a == nil || a.gate == nil {
		return nil
	}
	if err := a.validateReplacement(); err != nil || a.gate.Record == nil {
		return err
	}
	r := a.recovery()
	if beforeStop && r.WasRunning {
		r.StopPending, r.StoppingSince = true, startedAt
	}
	if err := a.gate.Record(r); err != nil {
		return err
	}
	a.recorded = &r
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
	// A plan accepted before the latest scan did not have to prove
	// non-expansion. Require fresh admission if a problem surfaced.
	if !a.gate.overBudget && current.diagnostic != "" {
		return errors.New("host allocation verification changed during recreation. Retry after verification")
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
	a.cleanupPending = false
	a.recoveryReason = reason
	a.uncertainID = replacementID
}

// CompleteRestore records that Docker has confirmed the original identity,
// network attachments and running state, and the replacement is absent.
func (a *Admission) CompleteRestore() {
	if a != nil {
		a.restored = true
	}
}

// MarkHandoffPending records a confirmed Start. Ambiguous starts must not
// authorize moving metadata while the predecessor still exists.
func (a *Admission) MarkHandoffPending() {
	if a != nil {
		a.handoffPending = true
	}
}

func (a *Admission) CompleteHandoff() {
	if a != nil {
		a.handoffPending = false
	}
}

// ProcessRestarted requires a new process after the ambiguous outcome. A
// restart between the last inspection and Stop is not proof of completion.
// StoppingSince is the old process start, retained for persisted records.
func (r Recovery) ProcessRestarted(startedAt string) bool {
	current, err := time.Parse(time.RFC3339Nano, startedAt)
	if err != nil || r.At.IsZero() || !current.After(r.At) {
		return false
	}
	if r.StoppingSince == "" {
		return true
	}
	previous, err := time.Parse(time.RFC3339Nano, r.StoppingSince)
	return err == nil && current.After(previous)
}

// MarkCleanupPending records a verified running replacement whose stopped
// predecessor could not be removed. Neither ID should be adjusted.
func (a *Admission) MarkCleanupPending(replacementID, reason string) {
	if a != nil {
		a.MarkRecoveryPending(replacementID, reason)
		a.cleanupPending = true
	}
}

// MarkStopPending prevents an early Running observation from confirming
// rollback when an outstanding Docker Stop may still terminate the process.
func (a *Admission) MarkStopPending(startedAt, reason string) {
	if a != nil {
		a.MarkRecoveryPending("", reason)
		a.stopPending, a.stoppingSince = true, startedAt
	}
}

// Finish journal work before taking the registry mutex. Keep the deployment
// reservation visible until both the journal and accounting are finalized.
func (a *Admission) closeJournal() {
	if a.gate == nil || a.gate.Record == nil {
		return
	}
	if !a.recoveryPending && (a.restored || a.replaced) && a.recorded != nil && a.gate.Settle != nil {
		if err := a.gate.Settle(*a.recorded); err != nil {
			a.MarkRecoveryPending("", "Could not confirm the final journal update")
		}
	}
	if a.recoveryPending {
		// A pre-Stop record survives a failed final write. Block admissions
		// until the sampler can reconcile the identity and save it again.
		_ = a.gate.Record(a.recovery())
	}
}

// AcknowledgeRecovery clears only a matching receipt from the inventory.
// A later operation on the same original ID must survive a late response.
// Accounting stays until the host measurement also covers this outcome.
func AcknowledgeRecovery(daemon string, r Recovery) {
	registry.Lock()
	defer registry.Unlock()
	outcomes := recreateOutcomes[daemon]
	if v, ok := outcomes[r.OriginalID]; ok && v.record == r {
		if v.restored == nil || registry.gates[daemon] == nil {
			delete(outcomes, r.OriginalID)
			if len(outcomes) == 0 {
				delete(recreateOutcomes, daemon)
			}
		} else {
			v.record = Recovery{}
			outcomes[r.OriginalID] = v
		}
	}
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

// JournalsRecreate reports whether a policy-owned durable journal will
// reconcile this operation on a later inventory.
func (a *Admission) JournalsRecreate() bool {
	return a != nil && a.recorded != nil && a.gate != nil && a.gate.Record != nil
}
