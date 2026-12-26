package adaptive

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func measure(t *testing.T, c *Controller, e *testEngine, h *host, n int) {
	t.Helper()
	for range n {
		c.tick(t.Context(), e.info.ID, h)
	}
}

func TestAdoptionKeepsFiniteCPUAtNormalPressure(t *testing.T) {
	for _, maxCPU := range []int{0, 10} {
		c, e, ep, p := fixture(t)
		p.Rules = append(p.Rules, runtimepolicy.Rule{Scope: "container", Target: "legacy", Priority: "critical", Adopt: true, MaxCPUPercent: maxCPU})
		e.resources["legacy"] = container.Resources{NanoCPUs: 3 * nanoPerCPU, Memory: 512 << 20}
		h := activate(t, c, e, ep, p)
		e.usage.CPU.Used = resourcemetrics.Number(.1)
		measure(t, c, e, h, p.Samples)
		require.Equal(t, "normal", h.sample.Pressure)
		require.EqualValues(t, 3*nanoPerCPU, e.resources["legacy"].NanoCPUs)
		e.usage.CPU.Used = resourcemetrics.Number(3.96)
		every := h.Changes["legacy"]
		every.At = time.Now().Add(-time.Hour)
		h.Changes["legacy"] = every
		measure(t, c, e, h, p.Samples)
		if maxCPU == 0 {
			require.EqualValues(t, 3*nanoPerCPU, e.resources["legacy"].NanoCPUs)
		} else {
			require.EqualValues(t, 2_960_000_000, e.resources["legacy"].NanoCPUs)
		}
		runtimepolicy.RemoveGate(e.info.ID)
	}
}

func TestRollbackKeepsDeferredCPUUntilSafe(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	measure(t, c, e, h, p.Samples)
	cp := h.Changes["worker"]
	cp.At = time.Now().Add(-time.Hour)
	h.Changes["worker"] = cp
	measure(t, c, e, h, 1)
	s, err := c.Request(t.Context(), ep, &Change{Revision: 2}, true)
	require.NoError(t, err)
	require.Equal(t, "observe", s.Policy.Mode)
	require.True(t, s.CanRollback)
	require.Contains(t, s.Message, "pending")
	require.EqualValues(t, 400000000, e.resources["worker"].NanoCPUs)
	require.EqualValues(t, 500000000, h.Changes["worker"].Original.NanoCPUs)
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, p.Samples)
	require.EqualValues(t, 400000000, e.resources["worker"].NanoCPUs, "Observe Only requires an explicit retry")
	s, err = c.Request(t.Context(), ep, &Change{Revision: s.Revision}, true)
	require.NoError(t, err)
	require.False(t, s.CanRollback)
	require.EqualValues(t, 500000000, e.resources["worker"].NanoCPUs)
}

type transientEngine struct {
	*testEngine
	calls     int
	lostReply bool
}

func (d *transientEngine) ContainerUpdate(ctx context.Context, id string, cfg container.UpdateConfig) (container.UpdateResponse, error) {
	d.calls++
	if d.calls == 1 {
		if d.lostReply {
			_, _ = d.testEngine.ContainerUpdate(ctx, id, cfg)
		}
		return container.UpdateResponse{}, errors.New("transient Docker error")
	}
	return d.testEngine.ContainerUpdate(ctx, id, cfg)
}

func TestReconcileTransientUpdateAndLostReply(t *testing.T) {
	for _, lost := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			e.info.ID = t.TempDir() // isolate daemon locks across virtual clocks
			d := &transientEngine{testEngine: e, lostReply: lost}
			c.open = func(*portainer.Endpoint) (engine, error) { return d, nil }
			h := activate(t, c, e, ep, p)
			for range p.Samples {
				time.Sleep(time.Second)
				measure(t, c, e, h, 1)
			}
			require.Equal(t, "critical", h.sample.Pressure)
			if lost {
				require.EqualValues(t, 450000000, h.Changes["worker"].Applied.NanoCPUs)
			} else {
				require.Empty(t, h.Changes)
				time.Sleep(time.Second)
				measure(t, c, e, h, 1)
				require.Equal(t, 1, d.calls, "respect retry backoff")
			}
			time.Sleep(31 * time.Second)
			measure(t, c, e, h, 1)
			require.EqualValues(t, 450000000, e.resources["worker"].NanoCPUs)
			require.EqualValues(t, 500000000, h.Changes["worker"].Original.NanoCPUs)
			require.Nil(t, h.Changes["worker"].Pending)
			require.Len(t, e.writes, 1)
		})
	}
}
func TestReconcilePersistedIntentAfterRestart(t *testing.T) {
	original := Limits{NanoCPUs: 500000000}
	target := Limits{NanoCPUs: 450000000}
	for _, actual := range []Limits{original, target, {NanoCPUs: 480000000}} {
		h := host{saved: saved{Changes: map[string]checkpoint{"id": {Original: original, Applied: original, Pending: &target}}}}
		h.resolveIntent("id", actual)
		cp, ok := h.Changes["id"]
		if actual == original {
			require.False(t, ok)
			continue
		}
		require.True(t, ok)
		require.Nil(t, cp.Pending)
		require.Equal(t, original, cp.Original)
		if actual == target {
			require.Equal(t, target, cp.Applied)
		} else {
			require.NotEqual(t, actual, cp.Applied)
		}
	}
}

func TestReservedCPURecoversWhenAdoptedRAMIsUnlimited(t *testing.T) {
	c, e, ep, p := fixture(t)
	p.Rules = append(p.Rules, runtimepolicy.Rule{Scope: "container", Target: "legacy", Priority: "normal", Adopt: true})
	h := activate(t, c, e, ep, p)
	measure(t, c, e, h, p.Samples)
	require.EqualValues(t, 450000000, e.resources["worker"].NanoCPUs)
	cp := h.Changes["worker"]
	cp.At = time.Now().Add(-time.Hour)
	h.Changes["worker"] = cp
	e.usage.CPU.Used = resourcemetrics.Number(.2)
	measure(t, c, e, h, p.Samples)
	require.EqualValues(t, 500000000, e.resources["worker"].NanoCPUs)
	require.Equal(t, "normal", h.sample.Pressure)
	require.Contains(t, h.message, "unlimited")
	_, err := runtimepolicy.Begin(t.Context(), e, portainer.RuntimeResourcePolicy{})
	require.ErrorContains(t, err, "over budget")
}

func TestHostLockContentionRetainsOriginalSampleDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, e, ep, p := fixture(t)
		e.info.ID = t.TempDir() // isolate daemon locks across virtual clocks
		h := activate(t, c, e, ep, p)
		e.usage.CPU.Used = resourcemetrics.Number(.3)
		time.Sleep(time.Second)
		measure(t, c, e, h, 1)
		old := h.sample
		release, err := runtimepolicy.LockHost(t.Context(), e.info.ID)
		require.NoError(t, err)
		time.Sleep(31 * time.Second)
		measure(t, c, e, h, 1)
		require.Equal(t, old, h.sample)
		release()
		next, err := runtimepolicy.Begin(t.Context(), e, portainer.RuntimeResourcePolicy{})
		require.NoError(t, err)
		next.Close()
		time.Sleep(45 * time.Second)
		_, err = runtimepolicy.Begin(t.Context(), e, portainer.RuntimeResourcePolicy{})
		require.ErrorContains(t, err, "stale")
	})
}

func TestAlternatingHighAndCriticalRetainSustainedHigh(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	for i := range 12 {
		e.usage.CPU.Used = resourcemetrics.Number([]float64{3.6, 3.9}[i%2])
		measure(t, c, e, h, 1)
	}
	band, n := h.decisionPressure()
	require.Equal(t, "high", band)
	require.Equal(t, p.Samples, n)
	require.Len(t, e.writes, 1)
	require.EqualValues(t, 450000000, e.resources["worker"].NanoCPUs)
	e.usage.CPU.Used = resourcemetrics.Number(.2)
	measure(t, c, e, h, 1)
	_, n = h.decisionPressure()
	require.Equal(t, 1, n)
}

func TestPartialRollbackReportsPersistedMode(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	measure(t, c, e, h, p.Samples)
	c.limits = func(*portainer.Endpoint) (portainer.RuntimeResourcePolicy, error) {
		return portainer.RuntimeResourcePolicy{}, errors.New("settings temporarily unavailable")
	}
	s, err := c.Request(t.Context(), ep, &Change{Revision: 2}, true)
	require.NoError(t, err)
	require.Equal(t, int64(3), s.Revision)
	require.Equal(t, "observe", s.Policy.Mode)
	require.True(t, s.CanRollback)
	require.Contains(t, s.Message, "could not finish")
}

func TestRepeatedRefusalClearsDurableIntent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, e, ep, p := fixture(t)
		e.info.ID = t.TempDir()
		h := activate(t, c, e, ep, p)
		e.ignore = true
		pending := false
		c.save = func(_ string, snapshot saved) error {
			pending = snapshot.Changes["worker"].Pending != nil
			return nil
		}
		for range p.Samples + 1 {
			time.Sleep(time.Duration(p.IntervalSeconds) * time.Second)
			measure(t, c, e, h, 1)
			require.False(t, pending)
		}
		require.Len(t, e.writes, 2)
		require.Empty(t, h.Changes)
	})
}
