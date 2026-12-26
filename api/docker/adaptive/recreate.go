package adaptive

import (
	"errors"
	"time"

	"github.com/docker/docker/api/types/container"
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
