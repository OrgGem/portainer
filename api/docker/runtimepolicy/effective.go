package runtimepolicy

import (
	"fmt"

	portainer "github.com/portainer/portainer/api"
)

// Overrides are stored once per daemon alongside its policy and revision.
// Zero inherits the setting, including the global build memory basis.
type Overrides struct {
	CPUPercent                int `json:"cpuPercent,omitempty" minimum:"0" maximum:"100"`
	MemoryPercent             int `json:"memoryPercent,omitempty" minimum:"0" maximum:"100"`
	BuildCPUPercent           int `json:"buildCPUPercent,omitempty" minimum:"0" maximum:"50"`
	BuildMemoryPercent        int `json:"buildMemoryPercent,omitempty" minimum:"0" maximum:"90"`
	MaxConcurrentBuilds       int `json:"maxConcurrentBuilds,omitempty" minimum:"0" maximum:"8"`
	MaxConcurrentDeployments  int `json:"maxConcurrentDeployments,omitempty" minimum:"0" maximum:"8"`
	DeploymentCooldownSeconds int `json:"deploymentCooldownSeconds,omitempty" minimum:"0" maximum:"3600"`
}

func (o Overrides) validate() error {
	for _, f := range []struct {
		name         string
		value, limit int
	}{
		{"container CPU", o.CPUPercent, 100}, {"container memory", o.MemoryPercent, 100},
		{"build CPU", o.BuildCPUPercent, portainer.ComposeBuildMaxCPUPercent},
		{"build memory", o.BuildMemoryPercent, portainer.ComposeBuildMaxAvailableMemoryPercent},
		{"concurrent builds", o.MaxConcurrentBuilds, 8}, {"concurrent deployments", o.MaxConcurrentDeployments, 8},
		{"deployment cooldown", o.DeploymentCooldownSeconds, 3600},
	} {
		if f.value < 0 || f.value > f.limit {
			return fmt.Errorf("host override for %s must be between 0 and %d", f.name, f.limit)
		}
	}
	return nil
}

// Conflict limits new edits only. A subsequent tightening of global policy
// takes effect immediately without requiring a rewrite of saved host data.
func (o Overrides) Conflict(previous Overrides, s *portainer.Settings) error {
	r, b, d := s.EffectiveRuntimeResourcePolicy(), s.EffectiveComposeBuildPolicy(), s.EffectiveDeploymentPolicy()
	for _, f := range []struct {
		name               string
		value, old, global int
	}{
		{"container CPU", o.CPUPercent, previous.CPUPercent, r.CPUPercent},
		{"container memory", o.MemoryPercent, previous.MemoryPercent, r.MemoryPercent},
		{"build CPU", o.BuildCPUPercent, previous.BuildCPUPercent, b.CPUPercent},
		{"build memory", o.BuildMemoryPercent, previous.BuildMemoryPercent, b.MemoryPercent},
		{"concurrent builds", o.MaxConcurrentBuilds, previous.MaxConcurrentBuilds, b.MaxConcurrentBuilds},
		{"concurrent deployments", o.MaxConcurrentDeployments, previous.MaxConcurrentDeployments, d.MaxConcurrentDeployments},
	} {
		if f.value != f.old && f.value > f.global {
			return fmt.Errorf("host %s cannot exceed the global limit of %d", f.name, f.global)
		}
	}
	if v := o.DeploymentCooldownSeconds; v != 0 && v != previous.DeploymentCooldownSeconds && v < d.CooldownSeconds {
		return fmt.Errorf("host deployment cooldown cannot be shorter than the global minimum of %d seconds", d.CooldownSeconds)
	}
	return nil
}

func tighten(value, override int) int {
	if override == 0 {
		return value
	}
	return min(value, override)
}

// PlannedRuntimePolicy is also used for the read-only Observe Only simulation.
// Only an enforcing gate can apply this policy to Docker admissions.
func PlannedRuntimePolicy(p portainer.RuntimeResourcePolicy, host AdaptivePolicy) portainer.RuntimeResourcePolicy {
	p = p.Normalized()
	p.Enabled = true
	p.HostCPUPercent = min(p.HostCPUPercent, 100-host.ReserveCPU)
	p.HostMemoryPercent = min(p.HostMemoryPercent, 100-host.ReserveMemory)
	p.CPUPercent = min(tighten(p.CPUPercent, host.Overrides.CPUPercent), p.HostCPUPercent)
	p.MemoryPercent = min(tighten(p.MemoryPercent, host.Overrides.MemoryPercent), p.HostMemoryPercent)
	return p
}

func EffectiveBuildPolicy(p portainer.ComposeBuildPolicy, host AdaptivePolicy) portainer.ComposeBuildPolicy {
	p = p.Normalized()
	if host.Mode == "hybrid" || host.Mode == "static" {
		p.CPUPercent = tighten(p.CPUPercent, host.Overrides.BuildCPUPercent)
		p.MemoryPercent = tighten(p.MemoryPercent, host.Overrides.BuildMemoryPercent)
		p.MaxConcurrentBuilds = tighten(p.MaxConcurrentBuilds, host.Overrides.MaxConcurrentBuilds)
	}
	return p
}

func EffectiveDeploymentPolicy(p portainer.DeploymentPolicy, host AdaptivePolicy) portainer.DeploymentPolicy {
	if host.Mode == "hybrid" || host.Mode == "static" {
		p.MaxConcurrentDeployments = tighten(p.MaxConcurrentDeployments, host.Overrides.MaxConcurrentDeployments)
		p.CooldownSeconds = max(p.CooldownSeconds, host.Overrides.DeploymentCooldownSeconds)
	}
	return p
}
