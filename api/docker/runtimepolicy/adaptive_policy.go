package runtimepolicy

import (
	"errors"
	"regexp"
	"strings"

	"github.com/portainer/portainer/pkg/memorypriority"
)

// AdaptivePolicy is scoped to a Docker daemon. Percentages are relative to
// the Docker host, except stepPercent, which is relative to the CPU ceiling.
type AdaptivePolicy struct {
	Overrides         Overrides              `json:"overrides,omitzero"`
	MemoryProtection  *memorypriority.Policy `json:"memoryProtection,omitempty"`
	Mode              string                 `json:"mode"` // inherit, observe, static, hybrid
	ReserveCPU        int                    `json:"reserveCPU"`
	ReserveMemory     int                    `json:"reserveMemory"`
	MinAvailableMiB   int                    `json:"minAvailableMiB"`
	IntervalSeconds   int                    `json:"intervalSeconds"`
	CooldownSeconds   int                    `json:"cooldownSeconds"`
	StepPercent       int                    `json:"stepPercent"`
	Samples           int                    `json:"samples"`
	CPUWeights        bool                   `json:"cpuWeights"`
	CPUQuota          bool                   `json:"cpuQuota"`
	MemoryReservation bool                   `json:"memoryReservation"`
	MemoryGrowth      bool                   `json:"memoryGrowth"`
	CPUThresholds     [3]int                 `json:"cpuThresholds"`
	MemoryThresholds  [3]int                 `json:"memoryThresholds"`
	Rules             []Rule                 `json:"rules"`
}

type Rule struct {
	Scope            string `json:"scope"`    // stack, service or container
	Target           string `json:"target"`   // project, project/service or exact name
	Priority         string `json:"priority"` // critical, high, normal, low, background
	MinCPUPercent    int    `json:"minCPUPercent"`
	MaxCPUPercent    int    `json:"maxCPUPercent"`
	MaxMemoryPercent int    `json:"maxMemoryPercent"`
	Adopt            bool   `json:"adopt"`
}

func DefaultAdaptivePolicy() AdaptivePolicy {
	return AdaptivePolicy{
		Mode: "inherit", ReserveCPU: 20, ReserveMemory: 20, MinAvailableMiB: 1024,
		IntervalSeconds: 30, CooldownSeconds: 180, StepPercent: 10, Samples: 3,
		CPUWeights: true, CPUQuota: true, MemoryReservation: true,
		CPUThresholds: [3]int{70, 85, 95}, MemoryThresholds: [3]int{75, 85, 92}, Rules: []Rule{},
	}
}

var resourceTarget = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func (p AdaptivePolicy) Validate() error {
	if err := p.Overrides.validate(); err != nil {
		return err
	}
	if m := p.MemoryProtection; m != nil {
		if err := m.Validate(); err != nil {
			return err
		}
		if m.Mode == "enforce" && p.Mode != "hybrid" {
			return errors.New("memory protection requires monitoring, and automatic stops require Hybrid")
		}
	}
	switch p.Mode {
	case "inherit", "observe", "static", "hybrid":
	default:
		return errors.New("select a resource policy mode")
	}
	if p.ReserveCPU < 10 || p.ReserveCPU > 90 || p.ReserveMemory < 10 || p.ReserveMemory > 90 || p.MinAvailableMiB < 128 || p.MinAvailableMiB > 1048576 {
		return errors.New("reserve 10–90% CPU and memory and 128–1048576 MiB of available memory")
	}
	if p.IntervalSeconds < 30 || p.IntervalSeconds > 600 || p.CooldownSeconds < p.IntervalSeconds || p.CooldownSeconds > 3600 || p.Samples < 2 || p.Samples > 10 || p.StepPercent < 1 || p.StepPercent > 25 {
		return errors.New("invalid sampling interval, cooldown, sample count or adjustment step")
	}
	for _, t := range [][3]int{p.CPUThresholds, p.MemoryThresholds} {
		if t[0] < 1 || t[0] >= t[1] || t[1] >= t[2] || t[2] > 99 {
			return errors.New("pressure thresholds must increase within 1–99%")
		}
	}
	if len(p.Rules) > 100 {
		return errors.New("at most 100 priority rules are allowed")
	}
	seen := map[[2]string]bool{}
	for _, r := range p.Rules {
		left, right, hasService := strings.Cut(r.Target, "/")
		if len(r.Target) > 255 || !resourceTarget.MatchString(left) || (hasService && !resourceTarget.MatchString(right)) || hasService != (r.Scope == "service") || (r.Scope != "service" && r.Scope != "container" && r.Scope != "stack") {
			return errors.New("use a stack name, project/service or container name for each priority rule")
		}
		key := [2]string{r.Scope, r.Target}
		if seen[key] {
			return errors.New("duplicate priority rule")
		}
		seen[key] = true
		switch r.Priority {
		case "critical", "high", "normal", "low", "background":
		default:
			return errors.New("invalid workload priority")
		}
		if r.MinCPUPercent < 0 || r.MinCPUPercent > 100 || r.MaxCPUPercent < 0 || r.MaxCPUPercent > 100 || r.MaxMemoryPercent < 0 || r.MaxMemoryPercent > 100 || r.MaxCPUPercent > 0 && r.MinCPUPercent > r.MaxCPUPercent {
			return errors.New("rule percentages must be 0–100 and minimum CPU cannot exceed maximum CPU")
		}
	}
	return nil
}

func (p AdaptivePolicy) RuleFor(name, stack, service string) Rule {
	name = strings.TrimPrefix(name, "/")
	best := Rule{Priority: "normal"}
	for _, r := range p.Rules {
		switch {
		case r.Scope == "container" && r.Target == name:
			return r
		case r.Scope == "service" && r.Target == stack+"/"+service:
			best = r
		case r.Scope == "stack" && r.Target == stack && best.Scope == "":
			best = r
		}
	}
	return best
}
