package adaptive

import (
	"errors"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

func (l Limits) sameCPU(other Limits) bool {
	return l.NanoCPUs == other.NanoCPUs && l.CPUQuota == other.CPUQuota && l.CPUPeriod == other.CPUPeriod
}

func (h *host) healthyForRecovery() bool {
	age := time.Since(h.sample.At)
	return h.sample.At.After(h.enforcedSince) && h.sample.Pressure == "normal" &&
		age >= -5*time.Second && age <= time.Duration(h.Policy.IntervalSeconds+15)*time.Second
}

// RecreateCPU recognizes only a confirmed, temporary adjustment on this
// daemon. A label alone cannot distinguish an operator's smaller quota from
// a temporary throttle. Zero means keep the inspected configuration.
func (c *Controller) RecreateCPU(daemon, id string, hostConfig *container.HostConfig) (int64, error) {
	entry, ok := c.hosts.Load(daemon)
	if !ok {
		return 0, nil
	}
	h := entry.(*host)
	// Admission already holds the daemon lock. Never wait for a policy
	// change that might itself be waiting for admission.
	if !h.mu.TryLock() {
		return 0, errors.New("resource policy is being reconciled, retry recreation shortly")
	}
	defer h.mu.Unlock()
	cp, ok := h.Changes[id]
	if !ok {
		return 0, nil
	}
	if cp.Pending != nil || h.needsSave {
		return 0, errors.New("wait for Docker to confirm the previous resource adjustment before recreating")
	}
	current := LimitsFrom(hostConfig)
	// Shares and memory can change independently of the throttle. Compare
	// Docker's exact CPU settings, even if a different quota and period
	// would give the same effective limit.
	if !current.sameCPU(cp.Applied) {
		return 0, nil
	}
	cpu := cpuLimit(current)
	if cpu == 0 {
		return 0, nil
	}
	target := cp.recoveryCPU()
	if target == 0 {
		return 0, errors.New("set a finite CPU ceiling and complete rollback before recreating this workload")
	}
	if target <= cpu {
		return 0, nil
	}
	if !enforcing(h.Policy) || !h.healthyForRecovery() {
		return 0, errors.New("CPU is temporarily reduced. Wait for a healthy host or finish rollback before recreating")
	}
	return target, nil
}

// CarryRecreateCPU preserves a temporary reduction across a direct Recreate
// when the host is overcommitted. Admission has already released the daemon
// lock. Retain the old checkpoint until Docker confirms which ID survived.
func (c *Controller) CarryRecreateCPU(daemon, oldID, newID string, current *container.HostConfig, ceiling int64) error {
	entry, ok := c.hosts.Load(daemon)
	if !ok || oldID == "" || newID == "" || oldID == newID {
		return errors.New("cannot identify the CPU recovery record")
	}
	h := entry.(*host)
	h.mu.Lock()
	defer h.mu.Unlock()
	revision, active := runtimepolicy.ReplacementRevision(daemon, oldID, newID)
	if !active || revision != h.Revision {
		return errors.New("resource policy changed during recreation. Refresh and retry")
	}
	cp, found := h.Changes[oldID]
	applied := LimitsFrom(current)
	_, duplicate := h.Changes[newID]
	// ApplyTo writes Docker's default CFS period explicitly. The original
	// was already matched exactly under the admission lock by RecreateCPU.
	prior := cp.Applied
	if prior.CPUQuota > 0 && prior.CPUPeriod == 0 && applied.CPUPeriod == defaultPeriod {
		prior.CPUPeriod = defaultPeriod
	}
	if !found || duplicate || cp.Pending != nil || h.needsSave || !enforcing(h.Policy) ||
		cpuLimit(applied) <= 0 || cpuLimit(applied) >= ceiling || ceiling > cp.recoveryCPU() || !prior.sameCPU(applied) {
		return errors.New("CPU settings changed during recreation. Retry after the next measurement")
	}
	// Never copy the predecessor's old RAM, shares or retry state.
	original := applied
	original.setCPU(ceiling)
	h.Changes[newID] = checkpoint{Name: cp.Name, Original: original, Applied: applied, At: time.Now().UTC()}
	if err := c.save(daemon, h.saved); err != nil {
		delete(h.Changes, newID)
		return err
	}
	h.event(cp.Name, "recreated", "Starting at the current CPU limit. Recovery is deferred until the host has capacity.")
	return nil
}
