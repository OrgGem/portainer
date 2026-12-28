package adaptive

import (
	"time"

	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

// PolicyValues uses the same units as the persisted settings. The builder's
// memory percentage may refer to available RAM rather than total host RAM.
type PolicyValues struct {
	CPUPercent                int                               `json:"cpuPercent" binding:"required"`
	MemoryPercent             int                               `json:"memoryPercent" binding:"required"`
	HostCPUPercent            int                               `json:"hostCPUPercent" binding:"required"`
	HostMemoryPercent         int                               `json:"hostMemoryPercent" binding:"required"`
	BuildCPUPercent           int                               `json:"buildCPUPercent" binding:"required"`
	BuildMemoryPercent        int                               `json:"buildMemoryPercent" binding:"required"`
	BuildMemoryBasis          portainer.ComposeBuildMemoryBasis `json:"buildMemoryBasis" binding:"required"`
	MaxConcurrentBuilds       int                               `json:"maxConcurrentBuilds" binding:"required"`
	MaxConcurrentDeployments  int                               `json:"maxConcurrentDeployments" binding:"required"`
	DeploymentCooldownSeconds int                               `json:"deploymentCooldownSeconds" binding:"required"`
}

type EffectivePolicy struct {
	Global            PolicyValues `json:"global" binding:"required"`
	Applied           PolicyValues `json:"applied" binding:"required"`
	Preview           PolicyValues `json:"preview" binding:"required"`
	Capacity          Capacity     `json:"capacity" binding:"required"`
	Warnings          []string     `json:"warnings,omitempty"`
	DeploymentEnabled bool         `json:"deploymentEnabled" binding:"required"`
	RuntimeEnabled    bool         `json:"runtimeEnabled" binding:"required"`
	LegacyBuild       bool         `json:"legacyBuild" binding:"required"`
	Enforcing         bool         `json:"enforcing" binding:"required"`
}

// Capacity is a sample, not an allocation promise. A zero is meaningful.
// Unknown counters (missing inventory, stale telemetry) are omitted.
type Capacity struct {
	CPUCores           int      `json:"cpuCores" binding:"required"`
	MemoryMiB          int64    `json:"memoryMiB" binding:"required"`
	BudgetCPUCores     float64  `json:"budgetCPUCores"`
	BudgetMemoryMiB    int64    `json:"budgetMemoryMiB"`
	ReservedCPUCores   *float64 `json:"reservedCPUCores,omitempty"`
	ReservedMemoryMiB  *int64   `json:"reservedMemoryMiB,omitempty"`
	RemainingCPUCores  *float64 `json:"remainingCPUCores,omitempty"`
	RemainingMemoryMiB *int64   `json:"remainingMemoryMiB,omitempty"`
	AvailableMiB       *int64   `json:"availableMiB,omitempty"`
	Reason             string   `json:"reason,omitempty"`
	Fresh              bool     `json:"fresh" binding:"required"`
}

func values(r portainer.RuntimeResourcePolicy, b portainer.ComposeBuildPolicy, d portainer.DeploymentPolicy) PolicyValues {
	return PolicyValues{
		CPUPercent: r.CPUPercent, MemoryPercent: r.MemoryPercent, HostCPUPercent: r.HostCPUPercent, HostMemoryPercent: r.HostMemoryPercent,
		BuildCPUPercent: b.CPUPercent, BuildMemoryPercent: b.MemoryPercent, BuildMemoryBasis: b.MemoryBasis, MaxConcurrentBuilds: b.MaxConcurrentBuilds,
		MaxConcurrentDeployments: d.MaxConcurrentDeployments, DeploymentCooldownSeconds: d.CooldownSeconds,
	}
}

// Retain only counters from the existing inventory pass, never Docker objects.
// Status reads do not trigger a second scan or a second builder reservation.
type capacitySample struct {
	at                            time.Time
	revision                      int64
	limits                        portainer.RuntimeResourcePolicy
	cores                         int
	total, cpu, memory, available int64
	problem                       string
}

func (h *host) captureCapacity(info system.Info, limits portainer.RuntimeResourcePolicy, b hostBudget, available int64) {
	h.capacity = capacitySample{at: h.sample.At, revision: h.Revision, limits: limits, cores: info.NCPU, total: info.MemTotal,
		cpu: b.cpu, memory: b.memory, available: available, problem: b.describe()}
}

func (h *host) capacityStatus(info system.Info, limits portainer.RuntimeResourcePolicy) Capacity {
	cpu, mem := runtimepolicy.HostBudget(info, limits, h.Policy)
	c := Capacity{CPUCores: info.NCPU, MemoryMiB: info.MemTotal >> 20, BudgetCPUCores: float64(cpu) / nanoPerCPU, BudgetMemoryMiB: max(0, mem) >> 20}
	s := h.capacity
	age := time.Since(h.sample.At)
	switch {
	case h.Policy.Mode == "inherit":
		c.Reason = "Select Observe Only to collect host capacity."
	case h.MemoryState.Incident:
		c.Reason = "Memory protection is handling an incident."
	case h.sample.Pressure == "" || h.sample.Pressure == "unavailable" || age < -5*time.Second || age > time.Duration(2*h.Policy.IntervalSeconds+15)*time.Second:
		c.Reason = "Waiting for a fresh host measurement."
	case s.revision != h.Revision || !s.at.Equal(h.sample.At) || s.limits != limits || s.cores != info.NCPU || s.total != info.MemTotal || h.needsSave:
		c.Reason = "Waiting for inventory under the current limits."
	default:
		c.Fresh = true
		c.AvailableMiB = new(h.sample.AvailableMiB)
		if s.problem != "" {
			c.Reason = s.problem
			return c
		}
		c.ReservedCPUCores = new(float64(cpu-s.cpu) / nanoPerCPU)
		c.ReservedMemoryMiB = new(toMiB(mem - s.memory))
		c.RemainingCPUCores = new(float64(s.cpu) / nanoPerCPU)
		floor := max(int64(h.Policy.MinAvailableMiB), toMiB(part(info.MemTotal, h.Policy.ReserveMemory)))
		c.RemainingMemoryMiB = new(max(0, min(s.memory>>20, s.available-floor)))
	}
	return c
}

func (h *host) effective(info system.Info, settings *portainer.Settings) *EffectivePolicy {
	r, b, d := settings.EffectiveRuntimeResourcePolicy(), settings.EffectiveComposeBuildPolicy(), settings.EffectiveDeploymentPolicy()
	preview := h.Policy
	preview.Mode = "static"
	planned := runtimepolicy.PlannedRuntimePolicy(r, preview)
	build := runtimepolicy.EffectiveBuildPolicy(b, preview)
	e := &EffectivePolicy{Global: values(r, b, d), Preview: values(planned, build, runtimepolicy.EffectiveDeploymentPolicy(d, preview)),
		DeploymentEnabled: d.Enabled, RuntimeEnabled: r.Enabled || enforcing(h.Policy), LegacyBuild: b.UseLegacyBuild, Enforcing: enforcing(h.Policy),
		Capacity: h.capacityStatus(info, r)}
	e.Applied = e.Global
	if e.Enforcing {
		e.Applied = e.Preview
	}
	if err := h.Policy.Overrides.Conflict(runtimepolicy.Overrides{}, settings); err != nil {
		e.Warnings = append(e.Warnings, "Global settings take precedence over saved overrides. "+err.Error()+".")
	}
	cpu, mem := runtimepolicy.HostBudget(info, r, h.Policy)
	switch {
	case b.UseLegacyBuild:
		e.Warnings = append(e.Warnings, "Static and Hybrid require the managed builder. Disable legacy builds before enforcing this policy.")
	case int64(info.NCPU)*(nanoPerCPU/100)*int64(build.CPUPercent) > cpu || build.MemoryBasis == portainer.ComposeBuildMemoryBasisTotal && info.MemTotal/100*int64(build.MemoryPercent) > mem:
		e.Warnings = append(e.Warnings, "The shared build budget exceeds the planned host ceiling. Reduce build limits before using Static or Hybrid.")
	}
	if !d.Enabled && (h.Policy.Overrides.MaxConcurrentDeployments != 0 || h.Policy.Overrides.DeploymentCooldownSeconds != 0) {
		e.Warnings = append(e.Warnings, "Deployment overrides are inactive until deployment limits are enabled in Settings.")
	}
	return e
}
