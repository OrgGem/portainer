package adaptive

import (
	"fmt"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestRecreateRevisionChangeRejectsTransfer(t *testing.T) {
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

			earlier := h.Revision
			p.Mode = "static"
			p.Rules = []runtimepolicy.Rule{{Scope: "stack", Target: "demo", Adopt: true, Priority: "normal", MaxCPUPercent: 5}}
			_, err = c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
			require.NoError(t, err)
			require.Equal(t, earlier+1, h.Revision)
			err = c.CarryRecreateCPU(e.info.ID, "job-0", "new", cfg, cpu)
			require.ErrorContains(t, err, "policy changed")
			require.NotContains(t, h.Changes, "new")
			require.ErrorContains(t, a.VerifyReplacement(), "policy changed")
		})
	}
}
