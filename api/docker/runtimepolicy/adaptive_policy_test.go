package runtimepolicy

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAdaptivePolicyRuleFor(t *testing.T) {
	p := DefaultAdaptivePolicy()
	stack := Rule{Scope: "stack", Target: "shop", Priority: "low", Adopt: true}
	service := Rule{Scope: "service", Target: "shop/db", Priority: "critical", MaxCPUPercent: 15}
	specific := Rule{Scope: "container", Target: "shop-db-1", Priority: "high", MinCPUPercent: 5}
	p.Rules = []Rule{stack, service, specific}
	require.NoError(t, p.Validate())
	for range 2 {
		// The most specific match wins as a complete rule. In particular, a
		// service does not inherit adoption from a broader stack rule.
		require.Equal(t, specific, p.RuleFor("/shop-db-1", "shop", "db"))
		require.Equal(t, specific, p.RuleFor("shop-db-1", "", ""))
		require.Equal(t, service, p.RuleFor("shop-db-2", "shop", "db"))
		require.Equal(t, stack, p.RuleFor("shop-web-1", "shop", "web"))
		require.Equal(t, Rule{Priority: "normal"}, p.RuleFor("shop-db-10", "other", "db"))
		slices.Reverse(p.Rules)
	}
}

func TestAdaptivePolicyValidate(t *testing.T) {
	p := DefaultAdaptivePolicy()
	require.Equal(t, "inherit", p.Mode)
	require.NoError(t, p.Validate())
	for _, mode := range []string{"observe", "static", "hybrid"} {
		p.Mode = mode
		require.NoError(t, p.Validate())
	}
	for name, mutate := range map[string]func(*AdaptivePolicy){
		"unknown mode":             func(p *AdaptivePolicy) { p.Mode = "automatic" },
		"insufficient CPU reserve": func(p *AdaptivePolicy) { p.ReserveCPU = 9 },
		"excessive RAM reserve":    func(p *AdaptivePolicy) { p.ReserveMemory = 91 },
		"minimum available":        func(p *AdaptivePolicy) { p.MinAvailableMiB = 127 },
		"too frequent":             func(p *AdaptivePolicy) { p.IntervalSeconds = 29 },
		"cooldown below interval":  func(p *AdaptivePolicy) { p.CooldownSeconds = p.IntervalSeconds - 1 },
		"single sample":            func(p *AdaptivePolicy) { p.Samples = 1 },
		"large step":               func(p *AdaptivePolicy) { p.StepPercent = 26 },
		"non-increasing CPU bands": func(p *AdaptivePolicy) { p.CPUThresholds = [3]int{70, 70, 95} },
		"reversed RAM bands":       func(p *AdaptivePolicy) { p.MemoryThresholds = [3]int{75, 95, 90} },
		"out of range":             func(p *AdaptivePolicy) { p.CPUThresholds = [3]int{1, 50, 100} },
		"too many rules":           func(p *AdaptivePolicy) { p.Rules = make([]Rule, 101) },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := p
			mutate(&candidate)
			require.Error(t, candidate.Validate())
		})
	}
}

func TestAdaptivePolicyRuleValidation(t *testing.T) {
	p := DefaultAdaptivePolicy()
	p.Mode = "observe"
	valid := Rule{Scope: "service", Target: "test_1/app.web-1", Priority: "background"}
	p.Rules = []Rule{valid}
	require.NoError(t, p.Validate())
	p.Rules = []Rule{valid, valid}
	require.ErrorContains(t, p.Validate(), "duplicate")
	for name, mutate := range map[string]func(*Rule){
		"invalid scope":    func(r *Rule) { r.Scope, r.Target = "host", "foo" },
		"missing project":  func(r *Rule) { r.Target = "api" },
		"missing service":  func(r *Rule) { r.Target = "shop/" },
		"extra segment":    func(r *Rule) { r.Target = "shop/api/test" },
		"not a service":    func(r *Rule) { r.Scope = "stack" },
		"glob":             func(r *Rule) { r.Target = "shop/*" },
		"oversize":         func(r *Rule) { r.Target = strings.Repeat("x", 254) + "/a" },
		"unknown priority": func(r *Rule) { r.Priority = "medium" },
		"min above max":    func(r *Rule) { r.MinCPUPercent, r.MaxCPUPercent = 20, 10 },
		"negative max":     func(r *Rule) { r.MaxCPUPercent = -1 },
		"RAM over 100":     func(r *Rule) { r.MaxMemoryPercent = 101 },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := valid
			mutate(&candidate)
			p.Rules = []Rule{candidate}
			require.Error(t, p.Validate())
		})
	}
}
