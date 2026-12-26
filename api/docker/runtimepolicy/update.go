package runtimepolicy

import (
	"errors"
	"fmt"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
)

// CheckManualUpdate runs after inspect. The daemon lock stays held across the
// Docker write. Commit records only actual RAM growth on success or a lost
// response. The immutable allocation already covers the aggregate budget.
func (a *Admission) CheckManualUpdate(info system.Info, policy portainer.RuntimeResourcePolicy, current container.InspectResponse, update *container.Resources) (bool, error) {
	if a == nil {
		// Hosts without active protection can still have a retained label.
		if currentGate(info.ID) != nil {
			return false, errors.New("host protection changed during update. Retry the operation")
		}
		return CheckHostUpdate(info.ID, current, update)
	}
	if a.release == nil || a.info.ID == "" || a.info.ID != info.ID {
		return false, errors.New("missing locked Docker host for resource update")
	}
	a.info, a.policy = info, policy
	return checkHostUpdate(info.ID, current, update, a)
}

// Compare exact quotas before rounding to nanocores. Compare whole cores
// first so the products of remainders fit even on large hosts.
func increasingCPU(host *container.HostConfig, update *container.Resources) (bool, error) {
	if update.NanoCPUs == 0 && update.CPUQuota == 0 {
		return false, nil
	}
	old, period := host.CPUQuota, host.CPUPeriod
	if period == 0 {
		period = 100000
	}
	if host.NanoCPUs > 0 {
		old, period = host.NanoCPUs, nano
	} else if period < 1000 || period > 1000000 {
		return false, errors.New("invalid current container CPU period")
	}
	// The first finite cap on unlimited CPU is a reduction.
	if old <= 0 {
		return false, nil
	}
	next, den := update.CPUQuota, update.CPUPeriod
	if update.NanoCPUs > 0 {
		next, den = update.NanoCPUs, nano
	}
	// checkUpdateLimits has already filled and validated the requested period.
	if next/den != old/period {
		return next/den > old/period, nil
	}
	return next%den*period > old%period*den, nil
}

func (g *hostGate) checkManualGrowth(id string, current container.InspectResponse, update *container.Resources, hold *Admission) error {
	cpu, err := increasingCPU(current.HostConfig, update)
	if err != nil {
		return err
	}
	var growth int64
	if old := current.HostConfig.Memory; old > 0 && update.Memory > old {
		growth = update.Memory - old
	}
	if !cpu && growth == 0 {
		return nil
	}
	if err := g.validate(); err != nil {
		return err
	}
	// Like automatic recovery, do not restore resources after a missed sample.
	if time.Since(g.sampleAt) > time.Duration(g.policy.IntervalSeconds+15)*time.Second || WaitingForDeployments(id, g.sampleAt) {
		return errors.New("wait for a fresh host measurement before increasing limits")
	}
	if g.pressure != "normal" {
		return fmt.Errorf("host pressure is %s. Wait for normal pressure before increasing CPU or memory", g.pressure)
	}
	if g.overBudget || g.diagnostic != "" {
		return errors.New("host is over budget. Reduce allocations before increasing CPU or memory")
	}
	item := container.Summary{ID: current.ID, Names: []string{current.Name}, Labels: current.Config.Labels}
	for _, d := range SnapshotDeployments(id).plans {
		if d.includes(item) {
			return errors.New("workload deployment in progress. Retry increasing limits after it finishes")
		}
	}
	reserve := int64(g.policy.MinAvailableMiB) * mib
	available := g.usableMiB()
	if hold != nil {
		if err := g.checkCurrentCeilings(hold, current, cpu, growth, update); err != nil {
			return err
		}
		reserve = reserveMemory(hold.info, g.policy)
		available = min(available, hold.info.MemTotal/mib)
	}
	_, builder := ActiveBuildBudget(id)
	pending := PendingMemory(id, g.sampleAt)
	spare := available*mib - reserve
	if builder < 0 || pending < 0 || spare <= builder || spare-builder <= pending || growth > spare-builder-pending {
		return errors.New("insufficient host memory to increase limits while preserving the minimum available")
	}
	if hold != nil {
		hold.requested = growth
	}
	return nil
}

func (g *hostGate) checkCurrentCeilings(hold *Admission, current container.InspectResponse, cpu bool, growth int64, update *container.Resources) error {
	info := hold.info
	if info.NCPU <= 0 || info.MemTotal <= 0 || !info.MemoryLimit || !info.CPUCfsQuota || !info.CPUCfsPeriod {
		return errors.New("Docker host cannot verify CPU and memory limits")
	}
	policy := g.effectivePolicy(hold.policy)
	if err := policy.Validate(); err != nil {
		return err
	}
	rule := g.policy.RuleFor(current.Name, current.Config.Labels["com.docker.compose.project"], current.Config.Labels["com.docker.compose.service"])
	cpuMax, memMax := containerCeilings(info, policy, rule)
	if cpu && (update.NanoCPUs > cpuMax || update.CPUQuota > quotaForCPU(cpuMax, update.CPUPeriod)) || growth > 0 && update.Memory > memMax {
		return errors.New("increase exceeds the current container resource policy")
	}

	return nil
}
