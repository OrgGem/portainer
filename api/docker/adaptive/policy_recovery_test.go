package adaptive

import (
	"context"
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

// Simulate an Agent outage after Docker applies the change, lasting through
// the immediate read-back. The following scheduled inspect can resolve it.
type interruptedWrite struct {
	*testEngine
	offline bool
}

func (e *interruptedWrite) ContainerUpdate(ctx context.Context, id string, cfg container.UpdateConfig) (container.UpdateResponse, error) {
	res, err := e.testEngine.ContainerUpdate(ctx, id, cfg)
	if err == nil && cfg.NanoCPUs == 250_000_000 {
		e.offline = true
		return res, errors.New("lost Docker response")
	}
	return res, err
}

func (e *interruptedWrite) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	if e.offline {
		e.offline = false
		return container.InspectResponse{}, errors.New("Agent offline")
	}
	return e.testEngine.ContainerInspect(ctx, id)
}

func TestRecreateResolvesInterruptedThrottleAcrossIndependentEdits(t *testing.T) {
	for _, manualCPU := range []bool{false, true} {
		t.Run(fmt.Sprintf("manualCPU=%t", manualCPU), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, e, ep, p := fixture(t)
				e.info.ID = t.TempDir()
				defer runtimepolicy.RemoveGate(e.info.ID)
				global := portainer.DefaultRuntimeResourcePolicy()
				global.CPUPercent = 25
				c.limits = func(*portainer.Endpoint) (portainer.RuntimeResourcePolicy, error) { return global, nil }
				e.items[0].Labels[runtimepolicy.Label] = "1000000000:536870912:0"
				r := e.resources["worker"]
				r.NanoCPUs = nanoPerCPU
				e.resources["worker"] = r
				cli := &interruptedWrite{testEngine: e}
				c.open = func(*portainer.Endpoint) (engine, error) { return cli, nil }
				h := activate(t, c, e, ep, p)
				for i := 0; i < 60 && h.Changes["worker"].Pending == nil; i++ {
					scheduledSamples(t, c, e, h, 1)
				}
				checkpoint := h.Changes["worker"]
				require.NotNil(t, checkpoint.Pending)
				require.EqualValues(t, 300_000_000, checkpoint.Applied.NanoCPUs)
				require.EqualValues(t, 250_000_000, checkpoint.Pending.NanoCPUs)
				r = e.resources["worker"]
				r.MemoryReservation, r.CPUShares = 200<<20, 600
				if manualCPU {
					r.NanoCPUs = 200_000_000
				}
				e.resources["worker"] = r
				e.usage.CPU.Used = resourcemetrics.Number(.1)
				scheduledSamples(t, c, e, h, 12)
				require.Equal(t, r, e.resources["worker"], "do not take over external edits")
				require.Nil(t, h.Changes["worker"].Pending)
				baseline, err := c.RecreateCPU(e.info.ID, "worker", &container.HostConfig{Resources: r})
				require.NoError(t, err)
				if manualCPU {
					require.Zero(t, baseline)
				} else {
					require.EqualValues(t, nanoPerCPU, baseline)
				}
				s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
				require.NoError(t, err)
				require.Equal(t, manualCPU, s.CanRollback)
				if !manualCPU {
					r.NanoCPUs = nanoPerCPU
				}
				require.Equal(t, r, e.resources["worker"])
			})
		})
	}
}

func TestPartialCPURollbackRetainsManualEditsOnRetry(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	measure(t, c, e, h, p.Samples)
	r := e.resources["worker"]
	require.EqualValues(t, 450_000_000, r.NanoCPUs)
	r.Memory, r.MemorySwap = 400<<20, 400<<20
	r.MemoryReservation, r.CPUShares = 180<<20, 700
	e.resources["worker"] = r
	global := portainer.DefaultRuntimeResourcePolicy()
	global.CPUPercent = 12 // 0.48 CPU for this 4-core host
	c.limits = func(*portainer.Endpoint) (portainer.RuntimeResourcePolicy, error) { return global, nil }
	for _, step := range []struct {
		used float64
		cpu  int64
	}{
		{3.96, 450_000_000},
		{.1, 480_000_000},
		{.1, 500_000_000},
	} {
		if step.cpu == 500_000_000 {
			global.CPUPercent = 20
		}
		e.usage.CPU.Used = resourcemetrics.Number(step.used)
		measure(t, c, e, h, 1)
		s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
		require.NoError(t, err)
		require.Equal(t, step.cpu < 500_000_000, s.CanRollback)
		r.NanoCPUs = step.cpu
		require.Equal(t, r, e.resources["worker"])
	}
}

func TestCPURecoveryRequiresSampleUnderCurrentPolicy(t *testing.T) {
	for _, observe := range []bool{false, true} {
		t.Run(fmt.Sprintf("viaObserve=%t", observe), func(t *testing.T) {
			c, e, ep, p := fixture(t)
			h := activate(t, c, e, ep, p)
			measure(t, c, e, h, p.Samples)
			if observe {
				_, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
				require.NoError(t, err)
			}
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			measure(t, c, e, h, 1)
			require.Equal(t, "normal", h.sample.Pressure)
			require.EqualValues(t, 5120, h.sample.AvailableMiB)
			p.Mode = "hybrid"
			p.MinAvailableMiB = 5500
			_, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
			require.NoError(t, err)
			_, err = c.RecreateCPU(e.info.ID, "worker", &container.HostConfig{Resources: e.resources["worker"]})
			require.ErrorContains(t, err, "healthy")
			s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
			require.NoError(t, err)
			require.True(t, s.CanRollback)
			require.EqualValues(t, 450_000_000, e.resources["worker"].NanoCPUs)
			measure(t, c, e, h, 1)
			require.Equal(t, "critical", h.sample.Pressure)
		})
	}
}

func TestIntervalChangeUsesLastCompletionTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, e, ep, p := fixture(t)
		e.info.ID = t.TempDir()
		defer runtimepolicy.RemoveGate(e.info.ID)
		p.IntervalSeconds, p.CooldownSeconds = 600, 600
		c.wake = make(chan struct{}, 1)
		e.usage.CPU.Used = resourcemetrics.Number(.1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s, err := c.Request(ctx, ep, &Change{Policy: p}, false)
		require.NoError(t, err)
		go c.Run(ctx)
		synctest.Wait()
		time.Sleep(15 * time.Second)
		p.IntervalSeconds, p.Mode = 30, "hybrid"
		s, err = c.Request(ctx, ep, &Change{Revision: s.Revision, Policy: p}, false)
		require.NoError(t, err)
		time.Sleep(14 * time.Second)
		synctest.Wait()
		current, err := c.Request(ctx, ep, nil, false)
		require.NoError(t, err)
		require.Equal(t, s.Sample.At, current.Sample.At, "respect minimum interval")
		time.Sleep(3 * time.Second)
		synctest.Wait()
		a, err := runtimepolicy.Begin(ctx, e, portainer.RuntimeResourcePolicy{})
		require.NoError(t, err)
		require.NotNil(t, a)
		a.Close()
	})
}

func TestFullAdoptionBatchStillRotatesManagedWorkloads(t *testing.T) {
	c, e, ep, p := fixture(t)
	worker := e.items[0]
	adoptedWorkers(e, maxInspect, 20_000_000)
	for _, v := range e.items {
		r := e.resources[v.ID]
		r.Memory, r.MemorySwap = 64<<20, 64<<20
		e.resources[v.ID] = r
	}
	peer := worker
	peer.ID, peer.Names = "peer", []string{"/peer"}
	e.resources["peer"] = e.resources["worker"]
	e.items = append(e.items, worker, peer)
	p.Rules = append(p.Rules, runtimepolicy.Rule{Scope: "stack", Target: "demo", Priority: "normal", Adopt: true})
	h := activate(t, c, e, ep, p)
	seen := map[string]int{}
	for range 20 {
		writes := len(e.writes)
		measure(t, c, e, h, 1)
		require.LessOrEqual(t, len(e.writes)-writes, maxUpdates)
		require.Len(t, h.workloads, maxInspect+1)
		for _, w := range h.workloads {
			seen[w.ID]++
		}
	}
	for _, v := range e.items[:maxInspect] {
		require.Equal(t, 20, seen[v.ID], "must inspect every active adoption")
	}
	for _, id := range []string{"worker", "peer"} {
		require.Equal(t, 10, seen[id])
		require.Less(t, e.resources[id].NanoCPUs, int64(500_000_000))
	}
}

func TestRollbackRequiresMeasurementAfterObserveDeployment(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	measure(t, c, e, h, p.Samples)
	_, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
	require.NoError(t, err)
	a, err := runtimepolicy.BeginReplacement(t.Context(), e, portainer.RuntimeResourcePolicy{})
	require.NoError(t, err)
	require.True(t, a.TrackingOnly())
	defer a.Close()
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, 1)
	require.Equal(t, "normal", h.sample.Pressure)
	for _, state := range []string{"running", "completed", "resampled"} {
		if state == "completed" {
			a.Close()
		}
		if state == "resampled" {
			measure(t, c, e, h, 1)
		}
		s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
		require.NoError(t, err)
		if state == "resampled" {
			require.False(t, s.CanRollback)
			require.EqualValues(t, 500_000_000, e.resources["worker"].NanoCPUs)
		} else {
			require.True(t, s.CanRollback, state)
			require.EqualValues(t, 450_000_000, e.resources["worker"].NanoCPUs, state)
		}
	}
}
