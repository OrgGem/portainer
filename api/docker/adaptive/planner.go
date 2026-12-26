package adaptive

import (
	"errors"
	"fmt"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

const (
	nanoPerCPU    = 1_000_000_000
	defaultPeriod = 100_000
	minQuota      = 1_000
	minNano       = minQuota * nanoPerCPU / defaultPeriod
	minMemory     = 6 << 20
)

type priorityProfile struct {
	shares      int64
	reservation int
	// Fraction of the original CPU ceiling at normal, elevated, high and critical pressure.
	retain [4]int
}

var profiles = map[string]priorityProfile{
	"critical":   {2048, 50, [4]int{100, 100, 100, 100}},
	"high":       {1536, 40, [4]int{100, 100, 100, 100}},
	"normal":     {1024, 30, [4]int{100, 100, 100, 75}},
	"low":        {512, 20, [4]int{100, 100, 75, 50}},
	"background": {256, 10, [4]int{100, 75, 50, 25}},
}

var pressureLevel = map[string]int{"normal": 0, "elevated": 1, "high": 2, "critical": 3}

// Plan calculates one step for a single container. Observe and hybrid produce
// the same proposal. The caller enforces the mode, cooldown, sample count,
// aggregate host budgets and drift checks before writing anything to Docker.
func Plan(p runtimepolicy.AdaptivePolicy, rule runtimepolicy.Rule, sample Sample, info system.Info, current, baseline Limits, cpuCap, memCap int64, managed bool) (Limits, string) {
	if p.Mode != "observe" && p.Mode != "hybrid" {
		return current, "Adaptive controls are disabled"
	}
	if !managed && !rule.Adopt {
		return current, "Unmanaged container. Explicit adoption required"
	}
	if managed && (cpuCap <= 0 || memCap <= 0) {
		return current, "Missing runtime allocation"
	}
	level, ok := pressureLevel[sample.Pressure]
	if !ok {
		return current, "Waiting for host metrics"
	}
	profile, ok := profiles[rule.Priority]
	if !ok || p.StepPercent < 1 || p.StepPercent > 25 {
		return current, "Invalid workload policy"
	}

	target := current
	var reasons []string
	retain := profile.retain[level]
	if p.CPUWeights && info.CPUShares {
		target.CPUShares = profile.shares
	}
	if p.CPUQuota && info.CPUCfsQuota && info.CPUCfsPeriod && info.NCPU > 0 {
		if err := planCPU(&target, baseline, p, rule, info.NCPU, cpuCap, retain, level == 0); err != nil {
			reasons = append(reasons, err.Error())
		}
	}

	if p.MemoryGrowth || p.MemoryReservation {
		if reason := planMemory(&target, baseline, p, rule, info, sample, memCap, retain, managed); reason != "" {
			reasons = append(reasons, reason)
		}
	}
	if target != current {
		reasons = append(reasons, fmt.Sprintf("%s priority at %s host pressure", rule.Priority, sample.Pressure))
	}
	if len(reasons) == 0 {
		return current, "Hold current limits"
	}
	return target, strings.Join(reasons, ". ")
}

// Lowering a live hard limit, even from unlimited, risks an immediate OOM.
// Only grow a finite, swap-coupled allocation when the host has spare RAM.
func planMemory(target *Limits, baseline Limits, p runtimepolicy.AdaptivePolicy, rule runtimepolicy.Rule, info system.Info, sample Sample, memCap int64, retain int, managed bool) string {
	if !info.MemoryLimit || info.MemTotal <= 0 {
		return "Memory controls unavailable"
	}
	if target.Memory < minMemory {
		return "Unlimited RAM requires a planned redeploy"
	}
	reserved := max(part(info.MemTotal, p.ReserveMemory), int64(p.MinAvailableMiB)<<20)
	limit := ceiling(info.MemTotal-reserved, info.MemTotal, memCap, rule.MaxMemoryPercent)
	if p.MemoryGrowth && managed && sample.Pressure == "normal" && target.Memory < limit &&
		info.SwapLimit && target.MemorySwap == target.Memory {
		spare := (sample.AvailableMiB << 20) - reserved
		delta := min(spare, limit-target.Memory, part(target.Memory, p.StepPercent))
		if delta > 0 {
			target.Memory += delta
			target.MemorySwap = target.Memory
		}
	}
	if p.MemoryReservation && limit >= minMemory {
		// Protect the operator's original reservation. Reduce only the
		// adaptive portion on low-priority workloads under pressure.
		soft := part(part(min(target.Memory, limit), profiles[rule.Priority].reservation), retain)
		target.MemoryReservation = max(minMemory, baseline.MemoryReservation, soft)
	}
	if target.Memory > limit {
		return "RAM above ceiling requires a planned redeploy"
	}
	return ""
}

func part(value int64, percent int) int64 {
	return value/100*int64(percent) + value%100*int64(percent)/100
}

func ceiling(limit, total, allocation int64, percent int) int64 {
	if allocation > 0 {
		limit = min(limit, allocation)
	}
	if percent > 0 {
		limit = min(limit, part(total, percent))
	}
	return limit
}

// Work in the container's native units. Docker rejects switching between
// NanoCPUs and CFS quota. Adopt an unlimited container with a positive CFS
// quota so future recovery stays bounded by its explicit ceiling.
func planCPU(target *Limits, baseline Limits, p runtimepolicy.AdaptivePolicy, rule runtimepolicy.Rule, cpus int, capNano int64, retain int, recovering bool) error {
	total := int64(cpus) * nanoPerCPU
	upper := ceiling(part(total, 100-p.ReserveCPU), total, capNano, rule.MaxCPUPercent)
	lower := part(total, rule.MinCPUPercent)
	value, original, floor := &target.NanoCPUs, baseline.NanoCPUs, int64(minNano)
	if *value == 0 {
		value, original, floor = &target.CPUQuota, baseline.CPUQuota, minQuota
		period := target.CPUPeriod
		if period == 0 {
			period = defaultPeriod
		}
		if period < 1000 || period > 1_000_000 {
			return errors.New("Unsupported CFS period")
		}
		if original <= 0 && capNano <= 0 && rule.MaxCPUPercent == 0 {
			return errors.New("Set a CPU ceiling before adopting unlimited CPU")
		}
		// Round down the ceiling and up the floor without multiplying the
		// full nanocore count by a period on high-core-count machines.
		upper = cpuQuota(upper, period)
		lower = lower/nanoPerCPU*period + (lower%nanoPerCPU*period+nanoPerCPU-1)/nanoPerCPU
	}
	if original > 0 {
		upper = min(upper, original)
	}
	if recovering && *value > upper && upper >= floor {
		return errors.New("Existing CPU exceeds the target. Keeping the running quota at normal pressure")
	}
	if upper < floor {
		return errors.New("CPU ceiling below Docker minimum")
	}
	// A configured minimum cannot relax a smaller original limit. Compute
	// each step from the fixed ceiling so successive samples never compound.
	goal := min(upper, max(floor, lower, part(upper, retain)))
	step := max(1, part(upper, p.StepPercent))
	switch {
	case *value <= 0:
		*value = max(goal, upper-step)
	case *value > goal && !recovering:
		// A tighter admission ceiling does not justify an immediate
		// reduction to an existing service. Converge one step at a time.
		*value = max(goal, *value-step)
	case *value < goal && recovering:
		*value = min(goal, *value+step)
	}
	return nil
}

func cpuQuota(nano, period int64) int64 {
	return nano/nanoPerCPU*period + nano%nanoPerCPU*period/nanoPerCPU
}

// Recovery uses the existing Docker representation. Round CFS quota down
// so the effective CPU increase never exceeds the available nanocores.
func (l *Limits) setCPU(nano int64) {
	if l.NanoCPUs > 0 {
		l.NanoCPUs = nano
		return
	}
	period := l.CPUPeriod
	if period == 0 {
		period = defaultPeriod
	}
	l.CPUQuota = cpuQuota(nano, period)
}

func LimitsFrom(h *container.HostConfig) Limits {
	if h == nil {
		return Limits{}
	}
	return Limits{
		NanoCPUs: h.NanoCPUs, CPUQuota: h.CPUQuota, CPUPeriod: h.CPUPeriod, CPUShares: h.CPUShares,
		Memory: h.Memory, MemorySwap: h.MemorySwap, MemoryReservation: h.MemoryReservation,
	}
}

// UpdateFor is also used for rollback. Docker ignores zero-valued updates,
// so reject attempts to clear limits or reset shares/reservations to zero.
// Never replay unrelated inspect data (including restart policy).
func UpdateFor(current, target Limits) (container.UpdateConfig, error) {
	var update container.UpdateConfig
	switch {
	case target.CPUPeriod != current.CPUPeriod:
		return update, errors.New("changing CPU period is not supported")
	case target.NanoCPUs != current.NanoCPUs && (target.NanoCPUs < minNano || current.NanoCPUs == 0 || target.CPUQuota != 0 || target.CPUPeriod != 0):
		return update, errors.New("invalid NanoCPUs update")
	case target.CPUQuota != current.CPUQuota && (target.CPUQuota < minQuota || target.NanoCPUs != 0):
		return update, errors.New("invalid CPU quota update")
	case target.CPUShares != current.CPUShares && (target.CPUShares < 2 || target.CPUShares > 262144):
		return update, errors.New("invalid CPU shares update")
	case target.Memory != current.Memory || target.MemorySwap != current.MemorySwap:
		if current.Memory < minMemory || target.Memory <= current.Memory || current.MemorySwap != current.Memory || target.MemorySwap != target.Memory {
			return update, errors.New("only bounded RAM growth with matching swap limit is supported")
		}
	}
	if target.MemoryReservation != current.MemoryReservation && (target.MemoryReservation < minMemory || target.MemoryReservation > target.Memory) {
		return update, errors.New("invalid memory reservation update")
	}
	if target.NanoCPUs != current.NanoCPUs {
		update.NanoCPUs = target.NanoCPUs
	}
	if target.CPUQuota != current.CPUQuota {
		update.CPUQuota = target.CPUQuota
	}
	if target.CPUShares != current.CPUShares {
		update.CPUShares = target.CPUShares
	}
	if target.MemoryReservation != current.MemoryReservation {
		update.MemoryReservation = target.MemoryReservation
	}
	if target.Memory != current.Memory {
		update.Memory, update.MemorySwap = target.Memory, target.MemorySwap
	}
	return update, nil
}
