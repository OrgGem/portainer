package adaptive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

type testEngine struct {
	stats        string
	started      string
	info         system.Info
	items        []container.Summary
	resources    map[string]container.Resources
	writes       []string
	lost, ignore bool
	usage        resourcemetrics.Usage
}

func (e *testEngine) Info(context.Context) (system.Info, error) {
	if e.lost {
		return system.Info{}, errors.New("Agent offline")
	}
	return e.info, nil
}
func (e *testEngine) Close() error { return nil }
func (e *testEngine) ContainerList(context.Context, container.ListOptions) ([]container.Summary, error) {
	return e.items, nil
}
func (e *testEngine) ContainerInspect(_ context.Context, id string) (container.InspectResponse, error) {
	for _, v := range e.items {
		if v.ID == id {
			return container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{
					ID: id, Name: v.Names[0],
					State:      &container.State{Running: true, StartedAt: e.started},
					HostConfig: &container.HostConfig{Resources: e.resources[id]},
				},
				Config: &container.Config{Labels: v.Labels},
			}, nil
		}
	}
	return container.InspectResponse{}, errors.New("not found")
}
func (e *testEngine) ContainerUpdate(_ context.Context, id string, cfg container.UpdateConfig) (container.UpdateResponse, error) {
	e.writes = append(e.writes, id)
	if !e.ignore {
		r := e.resources[id]
		if cfg.NanoCPUs != 0 {
			r.NanoCPUs = cfg.NanoCPUs
		}
		if cfg.CPUQuota != 0 {
			r.CPUQuota = cfg.CPUQuota
		}
		if cfg.CPUShares != 0 {
			r.CPUShares = cfg.CPUShares
		}
		if cfg.Memory != 0 {
			r.Memory = cfg.Memory
			r.MemorySwap = cfg.MemorySwap
		}
		if cfg.MemoryReservation != 0 {
			r.MemoryReservation = cfg.MemoryReservation
		}
		e.resources[id] = r
	}
	return container.UpdateResponse{}, nil
}
func fixture(t *testing.T) (*Controller, *testEngine, *portainer.Endpoint, runtimepolicy.AdaptivePolicy) {
	t.Helper()
	p, _, info, _ := plannerFixture()
	info.ID = t.Name()
	info.OSType = "linux"
	p.Mode = "observe"
	p.Rules = []runtimepolicy.Rule{{Scope: "service", Target: "lab/worker", Priority: "background"}}
	e := &testEngine{info: info, started: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano), resources: map[string]container.Resources{}}
	for _, id := range []string{"worker", "portainer-agent", "collector", "legacy"} {
		labels := map[string]string{"com.docker.compose.project": "lab", "com.docker.compose.service": id}
		if id == "worker" {
			labels[runtimepolicy.Label] = "500000000:536870912:0"
			e.resources[id] = container.Resources{NanoCPUs: 500000000, Memory: 512 << 20, MemorySwap: 512 << 20}
		}
		e.items = append(e.items, container.Summary{ID: id, Names: []string{"/" + id}, State: "running", Labels: labels})
	}
	n := resourcemetrics.Number
	e.usage = resourcemetrics.Usage{CPU: resourcemetrics.Metric{Used: n(3.96), Total: n(4)}, Memory: resourcemetrics.Metric{Used: n(3 << 30), Total: n(8 << 30)}}
	ep := &portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment}
	c := &Controller{
		endpoint: func(id portainer.EndpointID) (*portainer.Endpoint, error) {
			copy := *ep
			copy.ID = id
			return &copy, nil
		},
		open: func(*portainer.Endpoint) (engine, error) { return e, nil },
		read: func(context.Context, *portainer.Endpoint, system.Info) (resourcemetrics.Usage, error) {
			u := e.usage
			u.SampledAt = time.Now().UTC()
			return u, nil
		},
		save: func(string, saved) error { return nil },
		limits: func(*portainer.Endpoint) (portainer.RuntimeResourcePolicy, error) {
			return portainer.DefaultRuntimeResourcePolicy(), nil
		},
		collector: func(portainer.EndpointID, string) (string, error) { return "collector", nil },
	}
	t.Cleanup(func() { runtimepolicy.RemoveGate(info.ID) })
	return c, e, ep, p
}

func activate(t *testing.T, c *Controller, e *testEngine, ep *portainer.Endpoint, p runtimepolicy.AdaptivePolicy) *host {
	t.Helper()
	ctx := t.Context()
	p.Mode = "observe"
	_, err := c.Request(ctx, ep, &Change{Policy: p}, false)
	require.NoError(t, err)
	obj, _ := c.hosts.Load(e.info.ID)
	h := obj.(*host)
	c.tick(ctx, e.info.ID, h)
	require.Equal(t, "critical", h.sample.Pressure)
	require.Empty(t, e.writes)
	p.Mode = "hybrid"
	_, err = c.Request(ctx, ep, &Change{Revision: 1, Policy: p}, false)
	require.NoError(t, err)
	return h
}

func TestLocalAgentSharedBudgetAndNoDisruption(t *testing.T) {
	c, e, ep, p := fixture(t)
	ctx := t.Context()
	s, err := c.Request(ctx, ep, nil, false)
	require.NoError(t, err)
	require.Equal(t, "inherit", s.Policy.Mode)
	require.NotNil(t, s.History)
	require.NotNil(t, s.Workloads)
	agent := &portainer.Endpoint{ID: 2, Type: portainer.AgentOnDockerEnvironment}
	h := activate(t, c, e, agent, p)
	s, err = c.Request(ctx, ep, nil, false)
	require.NoError(t, err)
	require.Equal(t, 2, s.OwnerID)
	_, err = c.Request(ctx, ep, &Change{Revision: 1, Policy: p}, false)
	require.ErrorIs(t, err, ErrConflict)
	for i := 1; i < p.Samples; i++ {
		c.tick(ctx, e.info.ID, h)
		require.Empty(t, e.writes)
	}
	c.tick(ctx, e.info.ID, h)
	require.Equal(t, []string{"worker"}, e.writes)
	require.EqualValues(t, 450000000, e.resources["worker"].NanoCPUs)
	require.EqualValues(t, 512<<20, e.resources["worker"].Memory)
	require.Len(t, h.workloads, 2)
	for range 20 {
		c.tick(ctx, e.info.ID, h)
	}
	require.Len(t, e.writes, 1, "cooldown")
	_, err = runtimepolicy.Begin(ctx, e, portainer.RuntimeResourcePolicy{})
	require.ErrorContains(t, err, "critical")
	e.lost = true
	c.tick(ctx, e.info.ID, h)
	require.Equal(t, "unavailable", h.sample.Pressure)
	e.lost = false
	_, err = runtimepolicy.Begin(ctx, e, portainer.RuntimeResourcePolicy{})
	require.ErrorContains(t, err, "unavailable")
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	c.tick(ctx, e.info.ID, h)
	s, err = c.Request(ctx, agent, &Change{Revision: 2}, true)
	require.NoError(t, err)
	require.False(t, s.CanRollback)
	require.Equal(t, "observe", s.Policy.Mode)
	require.EqualValues(t, 500000000, e.resources["worker"].NanoCPUs)
	require.EqualValues(t, 512<<20, e.resources["worker"].Memory)
	require.EqualValues(t, 1024, e.resources["worker"].CPUShares)
	require.EqualValues(t, minMemory, e.resources["worker"].MemoryReservation)
	a, err := runtimepolicy.Begin(ctx, e, portainer.RuntimeResourcePolicy{})
	require.NoError(t, err)
	require.Nil(t, a)
}

func TestObserveDoesNotAcquireGateOrWriteUnderLoad(t *testing.T) {
	c, e, ep, p := fixture(t)
	_, err := c.Request(t.Context(), ep, &Change{Policy: p}, false)
	require.NoError(t, err)
	x, _ := c.hosts.Load(e.info.ID)
	h := x.(*host)
	for i := range 200 {
		e.usage.CPU.Used = resourcemetrics.Number(float64(i%101) / 25)
		c.tick(t.Context(), e.info.ID, h)
	}
	require.NotEqual(t, h.workloads[0].Current, h.workloads[0].Proposed)
	require.Empty(t, e.writes)
	require.LessOrEqual(t, len(h.History), 64)
	a, err := runtimepolicy.Begin(t.Context(), e, portainer.RuntimeResourcePolicy{})
	require.NoError(t, err)
	require.Nil(t, a)
	e.info.MemoryLimit = false
	p.Mode = "hybrid"
	_, err = c.Request(t.Context(), ep, &Change{Policy: p, Revision: 1}, false)
	require.ErrorIs(t, err, ErrConflict)
}

func TestVerifyWritesAndProtectExternalChanges(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	e.ignore = true
	for range p.Samples {
		c.tick(t.Context(), e.info.ID, h)
	}
	require.Equal(t, "critical", h.sample.Pressure)
	require.Len(t, e.writes, 1)
	require.Empty(t, h.Changes)
	e.ignore = false
	delete(h.retries, "worker") // next scheduled attempt
	c.tick(t.Context(), e.info.ID, h)
	require.Len(t, e.writes, 2)
	r := e.resources["worker"]
	r.CPUShares = 300
	e.resources["worker"] = r
	c.tick(t.Context(), e.info.ID, h)
	require.Contains(t, h.workloads[0].Reason, "outside")
	s, err := c.Request(t.Context(), ep, &Change{Revision: 2}, true)
	require.NoError(t, err)
	require.True(t, s.CanRollback)
	require.Len(t, e.writes, 2)
}

func TestPressureSignals(t *testing.T) {
	_, e, _, p := fixture(t)
	u := e.usage
	now := time.Now()
	u.SampledAt = now
	u.CPU.Used = resourcemetrics.Number(1)
	old := uint64(4)
	for _, v := range []struct {
		psi   float64
		kills uint64
		want  string
	}{{0, 4, "normal"}, {0, 1, "normal"}, {1, 4, "high"}, {5, 4, "critical"}, {0, 5, "elevated"}, {1, 5, "critical"}} {
		u.MemoryPSI = &v.psi
		u.OOMKills = &v.kills
		require.Equal(t, v.want, pressure(p, u, &old, e.info, now).Pressure)
	}
	require.Equal(t, "unavailable", pressure(p, u, nil, e.info, now.Add(time.Minute)).Pressure)
	u.Memory.Used = nil
	require.Equal(t, "unavailable", pressure(p, u, nil, e.info, now).Pressure)
}

func TestBoundedWorkUnderSimulatedPressure(t *testing.T) {
	c, e, ep, p := fixture(t)
	e.items = nil
	e.resources = map[string]container.Resources{}
	for i := range 150 {
		id := fmt.Sprintf("job-%03d", i)
		e.items = append(e.items, container.Summary{ID: id, Names: []string{"/" + id}, State: "running", Labels: map[string]string{runtimepolicy.Label: "20000000:12582912:0"}})
		e.resources[id] = container.Resources{NanoCPUs: 20000000, Memory: 12 << 20}
	}
	h := activate(t, c, e, ep, p)
	for range 35 {
		writes := len(e.writes)
		c.tick(t.Context(), e.info.ID, h)
		require.LessOrEqual(t, len(e.writes)-writes, maxUpdates)
		require.Len(t, h.workloads, maxInspect)
	}
	require.Len(t, h.Changes, 150)
	require.Len(t, h.History, 64)
	for _, r := range e.resources {
		require.LessOrEqual(t, r.NanoCPUs, int64(20000000))
		require.EqualValues(t, 12<<20, r.Memory)
	}
}
func (e *testEngine) ContainerStatsOneShot(context.Context, string) (container.StatsResponseReader, error) {
	return container.StatsResponseReader{Body: io.NopCloser(strings.NewReader(e.stats))}, nil
}

func TestMemoryGrowthRequiresDemandAndHeadroom(t *testing.T) {
	c, e, ep, p := fixture(t)
	p.MemoryGrowth = true
	r := e.resources["worker"]
	r.Memory = 256 << 20
	r.MemorySwap = r.Memory
	e.resources["worker"] = r
	h := activate(t, c, e, ep, p)
	e.usage.CPU.Used = resourcemetrics.Number(.2)
	e.stats = `{"memory_stats":{"usage":260000000,"limit":268435456,"stats":{"inactive_file":60000000}}}`
	for range p.Samples {
		c.tick(t.Context(), e.info.ID, h)
	}
	require.Equal(t, r.Memory, e.resources["worker"].Memory)
	e.stats = `{"memory_stats":{"usage":260000000,"limit":268435456,"stats":{"inactive_file":1000}}}`
	cp := h.Changes["worker"]
	cp.At = time.Now().Add(-10 * time.Minute)
	h.Changes["worker"] = cp
	c.tick(t.Context(), e.info.ID, h)
	after := e.resources["worker"]
	require.Greater(t, after.Memory, r.Memory)
	require.LessOrEqual(t, after.Memory, r.Memory+r.Memory/10)
	require.Equal(t, after.Memory, after.MemorySwap)
	_, err := c.Request(t.Context(), ep, &Change{Revision: 2}, true)
	require.NoError(t, err)
	require.Equal(t, after.Memory, e.resources["worker"].Memory)
}

func TestStaticAdmissionAndOptInAdoption(t *testing.T) {
	c, e, ep, p := fixture(t)
	p.Rules = append(p.Rules, runtimepolicy.Rule{Scope: "container", Target: "legacy", Priority: "low", MaxCPUPercent: 5, Adopt: true})
	h := activate(t, c, e, ep, p)
	e.usage.CPU.Used = resourcemetrics.Number(.5)
	p.Mode = "static"
	_, err := c.Request(t.Context(), ep, &Change{Policy: p, Revision: 2}, false)
	require.NoError(t, err)
	for range 5 {
		c.tick(t.Context(), e.info.ID, h)
	}
	require.Empty(t, e.writes)
	require.Contains(t, h.message, "unlimited")
	_, err = runtimepolicy.Begin(t.Context(), e, portainer.RuntimeResourcePolicy{})
	require.ErrorContains(t, err, "over budget")
	e.resources["legacy"] = container.Resources{CPUQuota: 20000, Memory: 384 << 20, MemorySwap: 384 << 20}
	c.tick(t.Context(), e.info.ID, h)
	a, err := runtimepolicy.Begin(t.Context(), e, portainer.RuntimeResourcePolicy{})
	require.NoError(t, err)
	require.NotNil(t, a)
	a.Close()
	e.resources["legacy"] = container.Resources{Memory: 384 << 20, MemorySwap: 384 << 20}
	p.Mode = "hybrid"
	_, err = c.Request(t.Context(), ep, &Change{Policy: p, Revision: 3}, false)
	require.NoError(t, err)
	for range p.Samples {
		c.tick(t.Context(), e.info.ID, h)
	}
	require.EqualValues(t, 20000, e.resources["legacy"].CPUQuota)
	require.EqualValues(t, 384<<20, e.resources["legacy"].Memory)
	s, err := c.Request(t.Context(), ep, &Change{Revision: 4}, true)
	require.NoError(t, err)
	require.False(t, s.CanRollback)
	require.EqualValues(t, 20000, e.resources["legacy"].CPUQuota, "rollback must not restore unlimited CPU")
}

func TestConcurrentPolicySavesOnlyOneRevisionWins(t *testing.T) {
	c, e, ep, p := fixture(t)
	errs := make(chan error, 20)
	for range 20 {
		go func() {
			_, err := c.Request(t.Context(), ep, &Change{Policy: p}, false)
			errs <- err
		}()
	}
	wins := 0
	for range 20 {
		err := <-errs
		if err == nil {
			wins++
		} else {
			require.ErrorIs(t, err, ErrConflict)
		}
	}
	require.Equal(t, 1, wins)
	require.Empty(t, e.writes)
}

func TestFailureSavingCheckpointMakesNoDockerChanges(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	c.save = func(string, saved) error { return errors.New("disk unavailable") }
	for range p.Samples {
		c.tick(t.Context(), e.info.ID, h)
	}
	require.Empty(t, e.writes)
	require.Empty(t, h.Changes)
	require.Equal(t, "unavailable", h.sample.Pressure)
}
