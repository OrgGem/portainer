package adaptive

import (
	"context"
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

func adoptedWorkers(e *testEngine, n int, cpu int64) {
	e.items = nil
	for i := range n {
		id := fmt.Sprintf("job-%d", i)
		e.items = append(e.items, container.Summary{ID: id, Names: []string{"/" + id}, State: "running", Labels: map[string]string{"com.docker.compose.project": "demo"}})
		e.resources[id] = container.Resources{NanoCPUs: cpu, Memory: 512 << 20, MemorySwap: 512 << 20}
	}
}

func scheduledSamples(t *testing.T, c *Controller, e *testEngine, h *host, n int) {
	t.Helper()
	for range n {
		time.Sleep(time.Duration(h.Policy.IntervalSeconds+1) * time.Second)
		measure(t, c, e, h, 1)
		require.NotEqual(t, "unavailable", h.sample.Pressure)
	}
}

func TestOvercommittedAdoptionsRecoverOnlyToTheHostBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, e, ep, p := fixture(t)
		e.info.ID = t.TempDir()
		defer runtimepolicy.RemoveGate(e.info.ID)
		adoptedWorkers(e, 5, nanoPerCPU)
		p.Rules = []runtimepolicy.Rule{{Scope: "stack", Target: "demo", Priority: "background", Adopt: true}}
		h := activate(t, c, e, ep, p)
		scheduledSamples(t, c, e, h, 60)
		for _, v := range e.items {
			require.EqualValues(t, 250_000_000, e.resources[v.ID].NanoCPUs)
		}

		e.usage.CPU.Used = resourcemetrics.Number(.1)
		var total int64
		for i := range 100 {
			scheduledSamples(t, c, e, h, 1)
			var next int64
			for _, v := range e.items {
				next += e.resources[v.ID].NanoCPUs
			}
			require.LessOrEqual(t, next, int64(3_200_000_000), "4 CPUs minus 20%% host reserve")
			if i < p.Samples-1 {
				require.EqualValues(t, 1_250_000_000, next)
			} else {
				require.GreaterOrEqual(t, next, total)
				require.LessOrEqual(t, next-total, int64(500_000_000), "one 10%% step per container")
			}
			total = next
		}
		require.EqualValues(t, 3_200_000_000, total)
		for _, v := range e.items {
			require.Greater(t, e.resources[v.ID].NanoCPUs, int64(250_000_000))
			require.EqualValues(t, nanoPerCPU, h.Changes[v.ID].recoveryCPU())
		}
		_, err := runtimepolicy.Begin(t.Context(), e, portainer.RuntimeResourcePolicy{})
		require.ErrorContains(t, err, "over budget", "restoration must not create admission credits")

		s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
		require.NoError(t, err)
		require.True(t, s.CanRollback)
		require.Len(t, h.Changes, 5)
		// Removing two workloads makes the other three full baselines fit.
		e.items = e.items[:3]
		count := len(e.writes)
		scheduledSamples(t, c, e, h, p.Samples)
		require.Len(t, e.writes, count, "Observe Only never retries a pending rollback")
		s, err = c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
		require.NoError(t, err)
		require.False(t, s.CanRollback)
		for _, v := range e.items {
			require.EqualValues(t, nanoPerCPU, e.resources[v.ID].NanoCPUs)
		}
	})
}

type completingDeployment struct {
	*testEngine
	lease *runtimepolicy.Admission
}

func (d *completingDeployment) ContainerList(ctx context.Context, opts container.ListOptions) ([]container.Summary, error) {
	items, err := d.testEngine.ContainerList(ctx, opts)
	d.lease.Commit()
	d.lease.Close()
	return items, err
}

func TestPrioritizedCPURecoveryRespectsBuildDeploymentAndStoppedReservations(t *testing.T) {
	for _, mode := range []string{"hybrid", "rollback", "observe", "completed-during-read"} {
		t.Run(mode, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			p.CPUWeights, p.MemoryReservation = false, false
			p.Rules = []runtimepolicy.Rule{
				{Scope: "container", Target: "job-0", Priority: "background", Adopt: true},
				{Scope: "container", Target: "job-1", Priority: "critical", Adopt: true},
			}
			adoptedWorkers(e, 2, 0)
			// 3.2 CPUs less 0.8 stopped, 0.8 pending, 0.65 building and
			// two 0.45 running quotas leaves only 0.05 CPU to restore.
			e.items = append(e.items, container.Summary{ID: "stopped", Names: []string{"/stopped"}, State: "exited", Labels: map[string]string{runtimepolicy.Label: "800000000:536870912:0"}})
			e.resources["stopped"] = container.Resources{NanoCPUs: 800_000_000, Memory: 512 << 20}
			for _, v := range e.items[:2] {
				r := e.resources[v.ID]
				r.CPUPeriod, r.CPUQuota = 50_000, 22_500
				e.resources[v.ID] = r
			}
			global := portainer.DefaultRuntimeResourcePolicy()
			global.Enabled = true
			a, err := runtimepolicy.Begin(t.Context(), e, global)
			require.NoError(t, err)
			defer a.Close()
			require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
			require.NoError(t, a.ReserveDeployment())
			release, err := runtimepolicy.ReserveBuild(t.Context(), e, e.info, global, 650_000_000, 128<<20)
			require.NoError(t, err)
			defer release()
			h := activate(t, c, e, ep, p)
			for _, v := range e.items[:2] {
				applied := LimitsFrom(&container.HostConfig{Resources: e.resources[v.ID]})
				base := applied
				base.CPUQuota = 50_000
				h.Changes[v.ID] = checkpoint{Name: v.ID, Original: base, Applied: applied, At: time.Now().Add(-time.Hour)}
			}
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			switch mode {
			case "completed-during-read":
				measure(t, c, e, h, p.Samples-1)
				c.open = func(*portainer.Endpoint) (engine, error) {
					return &completingDeployment{testEngine: e, lease: a}, nil
				}
				measure(t, c, e, h, 1)
			case "rollback":
				measure(t, c, e, h, 1)
				s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
				require.NoError(t, err)
				require.True(t, s.CanRollback)
				require.Len(t, h.Changes, 2)
			case "observe":
				p.Mode = "observe"
				_, err = c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
				require.NoError(t, err)
				measure(t, c, e, h, p.Samples)
				require.Empty(t, e.writes)
				require.Len(t, h.workloads, 2)
				require.Equal(t, "job-1", h.workloads[0].ID)
				require.EqualValues(t, 25_000, h.workloads[0].Proposed.CPUQuota)
				require.EqualValues(t, 22_500, h.workloads[1].Proposed.CPUQuota)
				return
			default:
				measure(t, c, e, h, p.Samples)
			}
			require.Equal(t, []string{"job-1"}, e.writes)
			require.EqualValues(t, 25_000, e.resources["job-1"].CPUQuota)
			require.EqualValues(t, 22_500, e.resources["job-0"].CPUQuota)
		})
	}
}

func TestUnlimitedRollbackRestoresOnlyTheVerifiedProtectionCeiling(t *testing.T) {
	for _, scenario := range []string{"healthy", "critical", "stale", "legacy", "missing-rule"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, e, ep, p := fixture(t)
				e.info.ID = t.TempDir()
				defer runtimepolicy.RemoveGate(e.info.ID)
				adoptedWorkers(e, 1, 0)
				p.Rules = []runtimepolicy.Rule{{Scope: "stack", Target: "demo", Priority: "low", Adopt: true, MaxCPUPercent: 25}}
				h := activate(t, c, e, ep, p)
				scheduledSamples(t, c, e, h, 45)
				const id = "job-0"
				require.EqualValues(t, 50_000, e.resources[id].CPUQuota)
				cp := h.Changes[id]
				require.EqualValues(t, 0, cpuLimit(cp.Original))
				require.EqualValues(t, nanoPerCPU, cp.ProtectedCPU)
				require.True(t, h.workloads[0].Adopted)
				require.Zero(t, h.workloads[0].OriginalCPU)
				require.EqualValues(t, nanoPerCPU, h.workloads[0].ProtectedCPU)
				if scenario != "critical" {
					e.usage.CPU.Used = resourcemetrics.Number(.1)
					scheduledSamples(t, c, e, h, 1)
				}
				switch scenario {
				case "stale":
					time.Sleep(2 * time.Minute)
				case "legacy", "missing-rule":
					cp.ProtectedCPU = 0
					h.Changes[id] = cp
					if scenario == "missing-rule" {
						h.Policy.Rules = nil
					}
				}
				s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
				require.NoError(t, err)
				require.Equal(t, "observe", s.Policy.Mode)
				if scenario == "critical" || scenario == "stale" || scenario == "missing-rule" {
					require.True(t, s.CanRollback)
					require.EqualValues(t, 50_000, e.resources[id].CPUQuota)
					require.Contains(t, s.Message, "pending")
					if scenario == "missing-rule" {
						return
					}
					e.usage.CPU.Used = resourcemetrics.Number(.1)
					scheduledSamples(t, c, e, h, p.Samples)
					require.EqualValues(t, 50_000, e.resources[id].CPUQuota)
					s, err = c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
					require.NoError(t, err)
				}
				require.False(t, s.CanRollback)
				require.Empty(t, h.Changes)
				require.EqualValues(t, 100_000, e.resources[id].CPUQuota)
			})
		})
	}
}
