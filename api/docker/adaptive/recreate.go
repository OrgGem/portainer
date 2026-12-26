package adaptive

import (
	"errors"
	"time"

	"github.com/docker/docker/api/types/container"
)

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
	if current != cp.Applied || cpuLimit(current) == 0 {
		return 0, nil
	}
	target := cp.recoveryCPU()
	if target == 0 {
		return 0, errors.New("set a finite CPU ceiling and complete rollback before recreating this workload")
	}
	if target <= cpuLimit(current) {
		return 0, nil
	}
	if !enforcing(h.Policy) || h.sample.Pressure != "normal" || time.Since(h.sample.At) > time.Duration(h.Policy.IntervalSeconds+15)*time.Second {
		return 0, errors.New("CPU is temporarily reduced. Wait for a healthy host or finish rollback before recreating")
	}
	return target, nil
}
