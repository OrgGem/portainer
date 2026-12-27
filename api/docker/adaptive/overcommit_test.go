package adaptive

import (
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestRecoveryWaitsForVerifiedSiblingLimit(t *testing.T) {
	c, e, ep, p := fixture(t)
	p.CPUWeights, p.MemoryReservation = false, false
	adoptedWorkers(e, 2, 0)
	p.Rules = []runtimepolicy.Rule{{Scope: "stack", Target: "demo", Priority: "background", Adopt: true},
		{Scope: "container", Target: "job-1", Priority: "normal", MaxCPUPercent: 25, Adopt: true}}
	current := e.resources["job-0"]
	current.NanoCPUs = nanoPerCPU / 2
	e.resources["job-0"] = current
	h := activate(t, c, e, ep, p)
	now := LimitsFrom(&container.HostConfig{Resources: current})
	orig := now
	orig.NanoCPUs = nanoPerCPU
	h.Changes["job-0"] = checkpoint{Name: "job-0", Original: orig, Applied: now, At: time.Now().Add(-time.Hour)}
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, p.Samples)
	require.Equal(t, []string{"job-1"}, e.writes)
	require.EqualValues(t, 100000, e.resources["job-1"].CPUQuota)
	require.EqualValues(t, 500000000, e.resources["job-0"].NanoCPUs)
	require.Contains(t, h.workloads[1].Reason, "job-1")
	measure(t, c, e, h, 1)
	require.EqualValues(t, 600000000, e.resources["job-0"].NanoCPUs)
}

func TestRecreateCarriesThrottleAcrossIDs(t *testing.T) {
	for _, period := range []int64{-1, 0, 50000} {
		t.Run(fmt.Sprintf("period=%d", period), func(t *testing.T) {
			c, e, ep, p := fixture(t)
			p.CPUWeights, p.MemoryReservation = false, false
			adoptedWorkers(e, 4, nanoPerCPU)
			p.Rules = []runtimepolicy.Rule{{Scope: "stack", Target: "demo", Priority: "background", Adopt: true}}
			h := activate(t, c, e, ep, p)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			for i := range 4 {
				id := fmt.Sprintf("job-%d", i)
				item := e.resources[id]
				item.NanoCPUs = nanoPerCPU / 2
				if period >= 0 {
					item.NanoCPUs, item.CPUPeriod, item.CPUQuota = 0, period, 25000
					if period == 0 {
						item.CPUQuota = 50000
					}
				}
				e.resources[id] = item
				now := LimitsFrom(&container.HostConfig{Resources: item})
				orig := now
				orig.setCPU(nanoPerCPU)
				h.Changes[id] = checkpoint{Name: id, Original: orig, Applied: now, At: time.Now().Add(-time.Hour)}
			}
			measure(t, c, e, h, 1)
			global := portainer.DefaultRuntimeResourcePolicy()
			_, err := runtimepolicy.BeginCreate(t.Context(), e, global)
			require.ErrorContains(t, err, "over budget")
			a, err := runtimepolicy.BeginReplacement(t.Context(), e, global)
			require.NoError(t, err)
			defer a.Close()
			cfg := &container.HostConfig{Resources: e.resources["job-0"]}
			cfg.MemoryReservation = 128 << 20
			baseline, err := c.RecreateCPU(e.info.ID, "job-0", cfg)
			require.NoError(t, err)
			require.EqualValues(t, nanoPerCPU, baseline)
			a.ReplaceContainer("job-0", cfg)
			labels := map[string]string{"com.docker.compose.project": "demo"}
			require.NoError(t, a.RestoreCPUForReplacement(cfg, labels, baseline))
			require.NoError(t, a.ApplyTo(cfg, labels, 1, "job-0", "demo", ""))
			require.EqualValues(t, 500000000, cpuLimit(LimitsFrom(cfg)))
			cpu, _, ok := runtimepolicy.Allocation(labels)
			require.True(t, ok)
			require.EqualValues(t, 800000000, cpu, "global 20 percent ceiling")
			require.Equal(t, cpu, a.DeferredCPU())
			require.NoError(t, a.ReserveDeployment())
			a.CommitReplacement("new")
			save := c.save
			c.save = func(string, saved) error { return errors.New("history unavailable") }
			require.ErrorContains(t, c.CarryRecreateCPU(e.info.ID, "job-0", "new", cfg, cpu), "history unavailable")
			require.NotContains(t, h.Changes, "new")
			require.Contains(t, h.Changes, "job-0")
			c.save = save
			require.NoError(t, c.CarryRecreateCPU(e.info.ID, "job-0", "new", cfg, cpu))
			e.items[0].ID, e.items[0].Labels = "new", labels
			e.resources["new"] = cfg.Resources
			measure(t, c, e, h, 1)
			require.EqualValues(t, 500000000, cpuLimit(LimitsFrom(cfg)))
			a.CompleteReplacement()
			a.Close()
			// Allow time for the replacement to start and free other capacity.
			e.items = e.items[:1]
			carried := h.Changes["new"]
			require.EqualValues(t, 800000000, carried.recoveryCPU())
			require.EqualValues(t, 128<<20, carried.Original.MemoryReservation)
			carried.At = time.Now().Add(-time.Hour)
			h.Changes["new"] = carried
			measure(t, c, e, h, 1)
			got := LimitsFrom(&container.HostConfig{Resources: e.resources["new"]})
			require.Greater(t, cpuLimit(got), int64(500000000))
			require.LessOrEqual(t, cpuLimit(got), cpu)
			require.EqualValues(t, 128<<20, got.MemoryReservation)
		})
	}
}

func TestRecreateRetainsBudgetUntilRollbackSample(t *testing.T) {
	for _, mode := range []string{"static", "hybrid"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, e, ep, p := fixture(t)
				e.info.ID = t.TempDir()
				defer runtimepolicy.RemoveGate(e.info.ID)
				p.CPUWeights, p.MemoryReservation = false, false
				adoptedWorkers(e, 1, 3*nanoPerCPU)
				p.Rules = []runtimepolicy.Rule{{Scope: "container", Target: "job-0", Priority: "normal", Adopt: true, MaxCPUPercent: 5}}
				global := portainer.DefaultRuntimeResourcePolicy()
				global.Enabled = true
				global.CPUPercent = 75
				c.limits = func(*portainer.Endpoint) (portainer.RuntimeResourcePolicy, error) { return global, nil }
				h := activate(t, c, e, ep, p)
				if mode == "static" {
					p.Mode = mode
					_, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
					require.NoError(t, err)
				}
				e.usage.CPU.Used = resourcemetrics.Number(.1)
				scheduledSamples(t, c, e, h, p.Samples)
				old := e.resources["job-0"]
				require.EqualValues(t, 3*nanoPerCPU, old.NanoCPUs)
				up, err := runtimepolicy.BeginReplacement(t.Context(), e, global)
				require.NoError(t, err)
				defer up.Close()
				cfg := &container.HostConfig{Resources: old}
				up.ReplaceContainer("job-0", cfg)
				up.ReserveRollbackMemory(true, cfg)
				require.NoError(t, up.ApplyTo(cfg, map[string]string{}, 1, "job-0", "demo", ""))
				require.EqualValues(t, 200000000, cfg.NanoCPUs)
				require.NoError(t, up.ReserveDeployment())
				check := func() {
					t.Helper()
					extra, err := runtimepolicy.BeginCreate(t.Context(), e, global)
					require.NoError(t, err)
					defer extra.Close()
					require.ErrorContains(t, extra.Apply(&container.HostConfig{}, map[string]string{}, 1), "CPU")
					small := &container.HostConfig{Resources: container.Resources{NanoCPUs: 200000000}}
					require.NoError(t, extra.Apply(small, map[string]string{}, 1), "avoid charging the same predecessor twice")
				}
				check()
				e.items[0].State = "exited"
				scheduledSamples(t, c, e, h, 1)
				check()
				e.items[0].State = "running"
				up.Close()
				check()
				scheduledSamples(t, c, e, h, 1)
				check()
			})
		})
	}
}
