package adaptive

import (
	"maps"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestRecreateNeedsVerifiedTemporaryCPU(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	measure(t, c, e, h, p.Samples)
	id := "worker"
	current := &container.HostConfig{Resources: e.resources[id]}
	require.EqualValues(t, 450000000, current.NanoCPUs)
	current.MemoryReservation = 200 << 20
	_, err := c.RecreateCPU(e.info.ID, id, current)
	require.ErrorContains(t, err, "healthy")
	for _, skew := range []time.Duration{-time.Hour, time.Hour} {
		h.sample = Sample{At: time.Now().Add(skew), Pressure: "normal"}
		_, err = c.RecreateCPU(e.info.ID, id, current)
		require.ErrorContains(t, err, "healthy")
	}
	h.sample = Sample{At: time.Now(), Pressure: "normal"}
	baseline, err := c.RecreateCPU(e.info.ID, id, current)
	require.NoError(t, err)
	require.EqualValues(t, 500000000, baseline)
	manual := *current
	manual.NanoCPUs = 350000000
	baseline, err = c.RecreateCPU(e.info.ID, id, &manual)
	require.NoError(t, err)
	require.Zero(t, baseline, "manual limits take precedence")
	cp := h.Changes[id]
	cp.Pending = &cp.Original
	h.Changes[id] = cp
	_, err = c.RecreateCPU(e.info.ID, id, current)
	require.ErrorContains(t, err, "confirm")
}

func TestRecreateCPUKeepsIndependentEdits(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cfs        bool
		edit       func(*container.Resources)
		maxPercent int
		wantCPU    int64
	}{
		{"memory reservation", false, func(r *container.Resources) { r.MemoryReservation = 200 << 20 }, 25, 500_000_000},
		{"CPU shares", true, func(r *container.Resources) { r.CPUShares = 600 }, 25, 500_000_000},
		{"lower global ceiling", true, func(r *container.Resources) { r.Memory, r.MemorySwap = 384<<20, 384<<20 }, 12, 480_000_000},
		{"manual quota", true, func(r *container.Resources) { r.CPUQuota = 20_000 }, 25, 200_000_000},
		{"manual period", true, func(r *container.Resources) { r.CPUPeriod = 200_000 }, 25, 225_000_000},
		{"equivalent manual CFS ratio", true, func(r *container.Resources) { r.CPUQuota, r.CPUPeriod = 90_000, 200_000 }, 25, 450_000_000},
		{"manual representation", false, func(r *container.Resources) { r.NanoCPUs, r.CPUQuota, r.CPUPeriod = 0, 45_000, 100_000 }, 25, 450_000_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			if tc.cfs {
				r := e.resources["worker"]
				r.NanoCPUs, r.CPUQuota, r.CPUPeriod = 0, 50_000, 100_000
				e.resources["worker"] = r
			}
			h := activate(t, c, e, ep, p)
			measure(t, c, e, h, p.Samples)
			require.EqualValues(t, 450_000_000, cpuLimit(h.Changes["worker"].Applied))
			current := e.resources["worker"]
			tc.edit(&current)
			e.resources["worker"] = current
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			measure(t, c, e, h, 1)

			global := portainer.DefaultRuntimeResourcePolicy()
			global.CPUPercent = tc.maxPercent
			a, err := runtimepolicy.BeginReplacement(t.Context(), e, global)
			require.NoError(t, err)
			defer a.Close()
			host := &container.HostConfig{Resources: current}
			labels := maps.Clone(e.items[0].Labels)
			baseline, err := c.RecreateCPU(e.info.ID, "worker", host)
			require.NoError(t, err)
			a.ReplaceContainer("worker", host)
			if baseline > 0 {
				require.NoError(t, a.RestoreCPUForReplacement(host, labels, baseline))
			}
			require.NoError(t, a.ApplyTo(host, labels, 1, "worker", "lab", "worker"))
			cpu, mem, valid := runtimepolicy.Allocation(labels)
			require.True(t, valid)
			require.Equal(t, tc.wantCPU, cpu)
			require.Equal(t, tc.wantCPU, cpuLimit(LimitsFrom(host)))
			require.Equal(t, current.CPUPeriod, host.CPUPeriod)
			require.Equal(t, current.CPUShares, host.CPUShares)
			require.Equal(t, current.Memory, mem)
			require.Equal(t, current.MemorySwap, host.MemorySwap)
			require.Equal(t, current.MemoryReservation, host.MemoryReservation)
		})
	}
}
