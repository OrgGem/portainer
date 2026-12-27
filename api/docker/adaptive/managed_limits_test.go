package adaptive

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func assertManagedAdmission(t *testing.T, e *testEngine, blocked bool) {
	t.Helper()
	a, err := runtimepolicy.BeginCreate(t.Context(), e, portainer.DefaultRuntimeResourcePolicy())
	if a != nil {
		defer a.Close()
	}
	if blocked {
		require.ErrorContains(t, err, "allocation")
		return
	}
	require.NoError(t, err)
	cfg := &container.HostConfig{Resources: container.Resources{Memory: 128 << 20, NanoCPUs: 100_000_000}}
	require.NoError(t, a.ApplyTo(cfg, map[string]string{}, 1, "new-worker", "", ""))
}

func TestManagedAllocationRotation(t *testing.T) {
	for _, mode := range []string{"hybrid", "static"} {
		t.Run(mode, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			e.items = nil
			good := container.Resources{NanoCPUs: 20_000_000, Memory: 12 << 20, MemorySwap: 12 << 20}
			for i := range 3 * maxInspect {
				id := fmt.Sprintf("job-%03d", i)
				e.items = append(e.items, container.Summary{ID: id, Names: []string{"/" + id}, State: "running", Labels: map[string]string{runtimepolicy.Label: "20000000:12582912:0"}})
				e.resources[id] = good
			}
			h := activate(t, c, e, ep, p)
			if mode == "static" {
				p.Mode = mode
				_, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
				require.NoError(t, err)
			}
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			scan := func(h *host, blocked bool) {
				t.Helper()
				c.tick(t.Context(), e.info.ID, h)
				require.Equal(t, "normal", h.sample.Pressure)
				require.Len(t, h.workloads, maxInspect)
				assertManagedAdmission(t, e, blocked)
			}
			// Neither an Observe Only sample nor a previous Server process
			// may substitute for a complete scan under the active policy.
			for pass := range 2 {
				if pass == 1 {
					h = &host{saved: h.saved}
				}
				scan(h, true)
				scan(h, true)
				scan(h, false)
			}
			target := e.items[h.cursor].ID
			high := good
			high.Memory, high.MemorySwap = 4800<<20, 4800<<20
			e.resources[target] = high
			e.writes = nil
			scan(h, true)
			require.Equal(t, high.Memory, h.workloads[0].Current.Memory)
			scan(h, true)
			require.NotContains(t, e.writes, target)
			require.Equal(t, high, e.resources[target])
			e.resources[target] = good
			scan(h, true) // A repair outside this batch has not been inspected.
			scan(h, false)
			if mode == "static" {
				require.Empty(t, e.writes)
			}
		})
	}
}

func TestManagedAllocationVerification(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limits  container.Resources
		blocked bool
	}{
		{"unlimited CPU", container.Resources{Memory: 512 << 20}, true},
		{"excess CPU", container.Resources{NanoCPUs: 500_000_001, Memory: 512 << 20}, true},
		{"excess quota", container.Resources{CPUQuota: 50001, CPUPeriod: 100000, Memory: 512 << 20}, true},
		{"unlimited RAM", container.Resources{NanoCPUs: 500_000_000}, true},
		{"excess RAM", container.Resources{NanoCPUs: 500_000_000, Memory: 6009 << 20}, true},
		{"lower limits", container.Resources{CPUQuota: 40000, CPUPeriod: 100000, Memory: 256 << 20}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			e.resources["worker"] = tc.limits
			h := activate(t, c, e, ep, p)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			measure(t, c, e, h, 1)
			assertManagedAdmission(t, e, tc.blocked)
			require.Empty(t, e.writes)
			e.items = e.items[1:]
			measure(t, c, e, h, 1)
			assertManagedAdmission(t, e, false)
		})
	}
}

type changedRecoveryEngine struct {
	*testEngine
	at, reads int
	failure   string
}

func (e *changedRecoveryEngine) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	item, err := e.testEngine.ContainerInspect(ctx, id)
	if id != "new" || err != nil {
		return item, err
	}
	e.reads++
	if e.reads == e.at {
		switch e.failure {
		case "timeout":
			return container.InspectResponse{}, context.DeadlineExceeded
		case "restart":
			item.State.Pid++
		case "limits":
			item.HostConfig.Memory = 6009 << 20
			item.HostConfig.MemorySwap = item.HostConfig.Memory
			e.resources[id] = item.HostConfig.Resources
		}
	}
	return item, nil
}

func TestRecoveryRequiresConsistentWriteProof(t *testing.T) {
	for _, failure := range []string{"timeout", "restart", "limits", "save"} {
		for _, at := range []int{3, 4} {
			if failure == "save" && at == 3 {
				continue
			}
			t.Run(fmt.Sprintf("%s-read%d", failure, at), func(t *testing.T) {
				c, e, ep, p := fixture(t)
				addManagedJob(e)
				h := activate(t, c, e, ep, p)
				e.usage.CPU.Used = resourcemetrics.Number(.1)
				measure(t, c, e, h, p.Samples-1)
				simulateRecreate(t, e, h, "cleanup")
				e.items = append(e.items[:len(e.items)-2], e.items[len(e.items)-1])
				probe := &changedRecoveryEngine{testEngine: e, at: at, failure: failure}
				c.open = func(*portainer.Endpoint) (engine, error) { return probe, nil }
				durable := true
				failSave := failure == "save"
				c.save = func(_ string, s saved) error {
					_, present := s.Recoveries["job"]
					if failSave && !present {
						return errors.New("cannot persist settlement")
					}
					durable = present
					return nil
				}
				measure(t, c, e, h, 1)
				require.Equal(t, at, probe.reads)
				require.True(t, durable)
				require.Contains(t, h.Recoveries, "job")
				require.Contains(t, runtimepolicy.RecoveryRecords(e.info.ID), "job")
				assertUnrelatedAdmission(t, e, true)
				if at == 3 {
					require.NotContains(t, e.writes, "new")
				}
				failSave = false
				r := e.resources["new"]
				r.Memory, r.MemorySwap = 512<<20, 512<<20
				e.resources["new"] = r
				measure(t, c, e, h, 1)
				require.False(t, durable)
				require.Empty(t, h.Recoveries)
				require.Empty(t, runtimepolicy.RecoveryRecords(e.info.ID))
				assertUnrelatedAdmission(t, e, false)
			})
		}
	}
}

func TestManagedRollbackRetainsScanProgress(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	measure(t, c, e, h, p.Samples)
	throttled := e.resources["worker"].NanoCPUs
	require.Less(t, throttled, int64(500_000_000))
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, 1)
	for i := range 2 * maxInspect {
		id := fmt.Sprintf("other-%03d", i)
		e.items = append(e.items, container.Summary{ID: id, Names: []string{"/" + id}, State: "running", Labels: map[string]string{runtimepolicy.Label: "20000000:12582912:0"}})
		e.resources[id] = container.Resources{NanoCPUs: 20_000_000, Memory: 12 << 20}
	}
	rollback := func() Status {
		s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
		require.NoError(t, err)
		require.Equal(t, "observe", s.Policy.Mode)
		return s
	}
	require.True(t, rollback().CanRollback)
	require.Equal(t, throttled, e.resources["worker"].NanoCPUs)
	measure(t, c, e, h, 2)
	require.False(t, rollback().CanRollback)
	require.EqualValues(t, 500_000_000, e.resources["worker"].NanoCPUs)
}

func TestRollbackRecoveryKeepsReceiptOnLostRead(t *testing.T) {
	for _, at := range []int{3, 4} {
		t.Run(fmt.Sprintf("read%d", at), func(t *testing.T) {
			c, e, ep, p := fixture(t)
			addManagedJob(e)
			h := activate(t, c, e, ep, p)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			measure(t, c, e, h, 1)
			simulateRecreate(t, e, h, "cleanup")
			e.items = append(e.items[:len(e.items)-2], e.items[len(e.items)-1])
			r := e.resources["new"]
			original := LimitsFrom(&container.HostConfig{Resources: r})
			r.NanoCPUs = 400_000_000
			e.resources["new"] = r
			h.Changes["new"] = checkpoint{Name: "job", Original: original, Applied: LimitsFrom(&container.HostConfig{Resources: r})}
			probe := &changedRecoveryEngine{testEngine: e, at: at, failure: "timeout"}
			c.open = func(*portainer.Endpoint) (engine, error) { return probe, nil }
			s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
			require.NoError(t, err)
			require.Equal(t, at, probe.reads)
			require.Equal(t, "observe", s.Policy.Mode)
			require.True(t, s.CanRollback)
			require.Contains(t, h.Recoveries, "job")
			require.Contains(t, runtimepolicy.RecoveryRecords(e.info.ID), "job")
			measure(t, c, e, h, 1)
			require.Empty(t, h.Recoveries)
			require.Empty(t, runtimepolicy.RecoveryRecords(e.info.ID))
		})
	}
}

func TestManagedDriftAllowsRepairButBlocksGrowth(t *testing.T) {
	c, e, ep, p := fixture(t)
	r := e.resources["worker"]
	r.NanoCPUs, r.Memory, r.MemorySwap = 300_000_000, 640<<20, 640<<20
	e.resources["worker"] = r
	h := activate(t, c, e, ep, p)
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, 1)
	assertManagedAdmission(t, e, true)

	item, err := e.ContainerInspect(t.Context(), "worker")
	require.NoError(t, err)
	update, err := runtimepolicy.BeginUpdate(t.Context(), e.info.ID)
	require.NoError(t, err)
	defer update.Close()
	policy := portainer.DefaultRuntimeResourcePolicy()
	_, err = update.CheckManualUpdate(e.info, policy, item, &container.Resources{NanoCPUs: 400_000_000})
	require.ErrorContains(t, err, "over budget")
	repair := container.Resources{Memory: 512 << 20}
	managed, err := update.CheckManualUpdate(e.info, policy, item, &repair)
	require.NoError(t, err)
	require.True(t, managed)
	require.Equal(t, repair.Memory, repair.MemorySwap)
	require.Empty(t, e.writes)
}

func TestManagedStoppedWorkloadIsAuditedWithoutUpdates(t *testing.T) {
	c, e, ep, p := fixture(t)
	addManagedJob(e)
	e.items = e.items[len(e.items)-1:]
	e.items[0].State = "exited"
	c.open = func(*portainer.Endpoint) (engine, error) { return cleanupEngine{e}, nil }
	e.resources["job"] = container.Resources{Memory: 512 << 20}
	h := activate(t, c, e, ep, p)
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, p.Samples)
	assertManagedAdmission(t, e, true)
	for _, v := range h.workloads {
		require.NotEqual(t, "job", v.ID)
	}
	require.Empty(t, e.writes)
	e.resources["job"] = container.Resources{NanoCPUs: 500_000_000, Memory: 512 << 20}
	measure(t, c, e, h, 1)
	assertManagedAdmission(t, e, false)
}
