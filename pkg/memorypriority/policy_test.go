package memorypriority

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestPolicyValidation(t *testing.T) {
	base := Policy{Mode: "enforce", ThresholdsMiB: Thresholds{LastResort: 256, Priority: 512, Standard: 1024, RecoverAbove: 1536}, RecoveryStableSeconds: 60}
	rule := Rule{Target: Target{Scope: "service", Value: "app/api"}, Tier: "priority", MinRunning: 1}
	base.KeepOrder = []Rule{rule}
	require.NoError(t, base.ValidateHost(4096))
	require.Error(t, base.ValidateHost(1536))
	for name, mutate := range map[string]func(*Policy){
		"disabled":       func(p *Policy) { p.Mode = "disabled" },
		"zero":           func(p *Policy) { p.ThresholdsMiB.LastResort = 0 },
		"unordered":      func(p *Policy) { p.ThresholdsMiB.Standard = 512 },
		"short-recovery": func(p *Policy) { p.RecoveryStableSeconds = 29 },
		"empty":          func(p *Policy) { p.KeepOrder = nil },
		"duplicate":      func(p *Policy) { p.KeepOrder = append(p.KeepOrder, rule) },
		"early-standard": func(p *Policy) {
			p.KeepOrder = append(p.KeepOrder, Rule{Target: Target{Scope: "stack", Value: "app"}, Tier: "locked"})
		},
		"unsafe-scope":    func(p *Policy) { p.KeepOrder[0].Target.Scope = "image" },
		"wildcard":        func(p *Policy) { p.KeepOrder[0].Target.Value = "app/*" },
		"missing-project": func(p *Policy) { p.KeepOrder[0].Target.Value = "api" },
		"too-long":        func(p *Policy) { p.KeepOrder[0].Target.Value = "app/" + strings.Repeat("a", 255) },
		"negative":        func(p *Policy) { p.KeepOrder[0].MinRunning = -1 },
		"container-floor": func(p *Policy) {
			p.KeepOrder[0].Target = Target{Scope: "container", Value: "api"}
			p.KeepOrder[0].MinRunning = 2
		},
	} {
		t.Run(name, func(t *testing.T) { p := base; p.KeepOrder = []Rule{rule}; mutate(&p); require.Error(t, p.Validate()) })
	}
	for _, s := range []string{`{}`, `{"minRunning":null}`, `{"minRunning":0,"force":true}`, `{"minRunning":"0"}`} {
		require.Error(t, json.Unmarshal([]byte(s), &Rule{}))
	}
	require.NoError(t, json.Unmarshal([]byte(`{"minRunning":0}`), &Rule{}))
}

func TestMemoryLocksAndExactMatches(t *testing.T) {
	p := Policy{ThresholdsMiB: Thresholds{LastResort: 256, Priority: 512, Standard: 1024, RecoverAbove: 1536}, KeepOrder: []Rule{
		{Target: Target{"stack", "project"}, Tier: "locked"},
		{Target: Target{"container", "worker"}, Tier: "lastResort"},
		{Target: Target{"service", "other/worker"}, Tier: "priority"},
		{Target: Target{"stack", "other"}, Tier: "standard"}}}
	for _, tc := range []struct{ name, project, service, tier string }{
		{"/worker", "project", "worker", "locked"}, {"worker", "other", "worker", "lastResort"}, {"worker-1", "other", "worker", "priority"}, {"web", "other", "web", "standard"}, {"worker-2", "others", "worker", ""},
	} {
		r, _, ok := p.Match(tc.name, tc.project, tc.service)
		require.Equal(t, tc.tier != "", ok)
		require.Equal(t, tc.tier, r.Tier)
	}
	for tier, threshold := range map[string]int64{"lastResort": 256, "priority": 512, "standard": 1024} {
		require.True(t, p.Eligible(tier, threshold))
		require.False(t, p.Eligible(tier, threshold+1))
		require.False(t, p.Eligible(tier, -1))
	}
	require.False(t, p.Eligible("locked", 0))
}
