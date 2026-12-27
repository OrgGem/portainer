package adaptive

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

// Emulate the Docker result in the fixture inventory. Execute the production
// admission and durable-record callbacks at the same handoffs as Recreate.
func simulateRecreate(t *testing.T, e *testEngine, h *host, outcome string) {
	t.Helper()
	i := len(e.items) - 1
	a, err := runtimepolicy.BeginReplacement(t.Context(), e, portainer.DefaultRuntimeResourcePolicy())
	require.NoError(t, err)
	defer a.Close()
	cfg := &container.HostConfig{Resources: e.resources["job"]}
	a.SetRecreateEndpoint(3)
	a.ReplaceContainer("job", cfg)
	a.ReserveRollbackMemory(true, cfg)
	labels := maps.Clone(e.items[i].Labels)
	require.NoError(t, a.ApplyTo(cfg, labels, 1, "/job", "", ""))
	require.NoError(t, a.ReserveDeployment())
	started := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	require.NoError(t, a.VerifyBeforeStop(started))
	require.True(t, h.Recoveries["job"].WasRunning)
	require.True(t, h.Recoveries["job"].StopPending)
	require.Equal(t, started, h.Recoveries["job"].StoppingSince)
	e.items[i].State = "exited"
	e.items[i].Names = []string{"/job-old"}
	switch outcome {
	case "restored":
		// Docker rejected Create, then Rename and Start of the original succeeded.
		e.items[i].Names = []string{"/job"}
		e.items[i].State = "running"
		a.CompleteRestore()
	case "replaced", "cleanup", "unknown", "handoff":
		a.CommitReplacement("new")
		require.NoError(t, a.VerifyReplacement())
		require.False(t, h.Recoveries["job"].StopPending)
		e.resources["new"] = cfg.Resources
		newItem := container.Summary{ID: "new", Names: []string{"/job"}, State: "running", Labels: labels}
		if outcome == "cleanup" || outcome == "handoff" {
			e.items = append(e.items, newItem)
			a.MarkHandoffPending()
			if outcome == "handoff" {
				a.MarkRecoveryPending("new", "cannot verify the original after Start")
			} else {
				a.MarkCleanupPending("new", "previous container is stopped but removal failed")
				a.CompleteHandoff()
			}
		} else {
			e.items[i] = newItem
			if outcome == "unknown" {
				a.MarkRecoveryPending("new", "Inspect timed out")
			} else {
				a.CompleteReplacement()
			}
		}
	default:
		t.Fatal("bad simulation")
	}
}

func addManagedJob(e *testEngine) {
	e.items = append(e.items, container.Summary{ID: "job", Names: []string{"/job"}, State: "running", Labels: map[string]string{runtimepolicy.Label: "500000000:536870912:0"}})
	e.resources["job"] = container.Resources{NanoCPUs: 500000000, Memory: 512 << 20, MemorySwap: 512 << 20}
}

func assertUnrelatedAdmission(t *testing.T, e *testEngine, blocked bool) {
	t.Helper()
	a, err := runtimepolicy.BeginCreate(t.Context(), e, portainer.DefaultRuntimeResourcePolicy())
	if a != nil {
		defer a.Close()
	}
	if blocked {
		require.ErrorContains(t, err, "unavailable")
		return
	}
	require.NoError(t, err)
	require.NotNil(t, a)
	require.NoError(t, a.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "unrelated", "", ""))
}

func TestVerifiedRecreateSettlesBeforeNextSample(t *testing.T) {
	for _, mode := range []string{"static", "hybrid"} {
		for _, outcome := range []string{"restored", "replaced"} {
			t.Run(mode+"/"+outcome, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, e, ep, p := fixture(t)
					id := t.TempDir()
					e.info.ID = id
					defer runtimepolicy.RemoveGate(id)
					var disk []byte
					c.save = func(_ string, s saved) error { var err error; disk, err = json.Marshal(s); return err }
					addManagedJob(e)
					h := activate(t, c, e, ep, p)
					if mode == "static" {
						p.Mode = mode
						_, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
						require.NoError(t, err)
					}
					e.usage.CPU.Used = resourcemetrics.Number(.1)
					scheduledSamples(t, c, e, h, p.Samples)
					simulateRecreate(t, e, h, outcome)
					require.Empty(t, h.Recoveries)
					require.Empty(t, runtimepolicy.RecoveryRecords(id))
					require.Positive(t, runtimepolicy.PendingMemory(id, h.sample.At))
					var restored saved
					require.NoError(t, json.Unmarshal(disk, &restored))
					require.Empty(t, restored.Recoveries)
					runtimepolicy.RemoveGate(id)
					h = &host{saved: restored, enforcedSince: time.Now()}
					c.hosts.Store(id, h)
					runtimepolicy.SetGate(id, h.Policy, time.Time{}, "unavailable", 0)
					for _, state := range []string{"exited", "restarting", "running"} {
						job := &e.items[len(e.items)-1]
						job.State = state
						if state == "running" {
							job.Names = []string{"/renamed"}
						}
						scheduledSamples(t, c, e, h, 1)
						assertUnrelatedAdmission(t, e, false)
					}
				})
			})
		}
	}
}

func TestPolicyRollbackAfterRecreate(t *testing.T) {
	for _, outcome := range []string{"control", "restored", "replaced", "active", "interrupted"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, e, ep, p := fixture(t)
				e.info.ID = t.TempDir()
				defer runtimepolicy.RemoveGate(e.info.ID)
				h := activate(t, c, e, ep, p)
				scheduledSamples(t, c, e, h, p.Samples)
				e.usage.CPU.Used = resourcemetrics.Number(.1)
				addManagedJob(e)
				scheduledSamples(t, c, e, h, 1)
				require.EqualValues(t, 450000000, e.resources["worker"].NanoCPUs)
				require.True(t, h.status(e.info).CanRollback)
				count := len(e.writes)
				if outcome == "active" {
					a, err := runtimepolicy.BeginReplacement(t.Context(), e, portainer.DefaultRuntimeResourcePolicy())
					require.NoError(t, err)
					defer a.Close()
					cfg := &container.HostConfig{Resources: e.resources["job"]}
					a.ReplaceContainer("job", cfg)
					a.ReserveRollbackMemory(true, cfg)
					require.NoError(t, a.ApplyTo(cfg, maps.Clone(e.items[len(e.items)-1].Labels), 1, "job", "", ""))
					require.NoError(t, a.ReserveDeployment())
					require.NoError(t, a.VerifyReplacement())
				} else if outcome == "interrupted" {
					// Recover an interrupted Server journal from a current Docker list,
					// independent of the older but still healthy pressure sample.
					h.Recoveries = map[string]runtimepolicy.Recovery{"job": {OriginalID: "job", Name: "job", WasRunning: true, At: time.Now()}}
				} else if outcome != "control" {
					simulateRecreate(t, e, h, outcome)
				}
				time.Sleep(time.Second)
				s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
				require.NoError(t, err)
				require.Equal(t, "observe", s.Policy.Mode)
				require.False(t, s.RollbackPending)
				require.False(t, s.CanRollback)
				require.Len(t, e.writes, count+1)
				require.EqualValues(t, 500000000, e.resources["worker"].NanoCPUs)
			})
		})
	}
}

type cleanupEngine struct{ *testEngine }

func (e cleanupEngine) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	item, err := e.testEngine.ContainerInspect(ctx, id)
	if err == nil && id == "job" {
		item.State.Running = false
	}
	return item, err
}

func TestCleanupOnlyRestrictsVerifiedPair(t *testing.T) {
	for _, scenario := range []string{"bounded", "unlimited", "both-running", "missing-label", "over-label"} {
		t.Run(scenario, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			p.CPUWeights, p.MemoryReservation = false, false
			addManagedJob(e)
			h := activate(t, c, e, ep, p)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			measure(t, c, e, h, p.Samples)
			simulateRecreate(t, e, h, "cleanup")
			assertUnrelatedAdmission(t, e, true)
			// The final Inspect may have failed after a confirmed handoff.
			// Keep blocking the host until both states and limits are verified.
			c.handoff = func(portainer.EndpointID, string, string) error {
				t.Fatal("must not repeat a completed handoff")
				return nil
			}
			if scenario == "bounded" {
				// The replacement is not stable on the first inventory.
				replacement := &e.items[len(e.items)-1]
				replacement.State = "restarting"
				c.tick(t.Context(), e.info.ID, h)
				require.True(t, h.Recoveries["job"].CleanupPending)
				require.False(t, h.Recoveries["job"].HandoffPending)
				require.Empty(t, h.heldIDs)
				assertUnrelatedAdmission(t, e, true)
				replacement.State = "running"
			}
			c.open = func(*portainer.Endpoint) (engine, error) { return cleanupEngine{e}, nil }
			old := e.resources["job"]
			switch scenario {
			case "unlimited":
				old.Memory = 0
			case "both-running":
				e.items[len(e.items)-2].State = "running"
			case "missing-label":
				delete(e.items[len(e.items)-2].Labels, runtimepolicy.Label)
			case "over-label":
				old.NanoCPUs++
			}
			e.resources["job"] = old
			c.tick(t.Context(), e.info.ID, h)
			blocked := scenario != "bounded"
			assertUnrelatedAdmission(t, e, blocked)
			s := h.status(e.info)
			require.Len(t, s.Recoveries, 1)
			require.Equal(t, blocked, s.Recoveries[0].BlocksAdmissions)
			require.Equal(t, "new", s.Recoveries[0].ReplacementID)
			if blocked {
				return
			}
			require.EqualValues(t, 1024, h.heldMiB)
			for _, id := range []string{"job", "new"} {
				a, err := runtimepolicy.BeginReplacement(t.Context(), e, portainer.DefaultRuntimeResourcePolicy())
				require.NoError(t, err)
				a.ReplaceContainer(id)
				require.ErrorContains(t, a.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, id, "", ""), "cleanup")
				a.Close()
			}
			e.items = append(e.items[:len(e.items)-2], e.items[len(e.items)-1])
			c.tick(t.Context(), e.info.ID, h)
			require.Empty(t, h.status(e.info).Recoveries)
			require.Empty(t, h.heldIDs)
		})
	}
}

func TestDeferredHandoffRetriesOriginatingEndpoint(t *testing.T) {
	c, e, ep, p := fixture(t)
	addManagedJob(e)
	h := activate(t, c, e, ep, p)
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, p.Samples)
	simulateRecreate(t, e, h, "unknown")
	attempts := 0
	c.handoff = func(ep portainer.EndpointID, oldID, newID string) error {
		require.EqualValues(t, 3, ep)
		require.Equal(t, "job", oldID)
		require.Equal(t, "new", newID)
		attempts++
		if attempts == 1 {
			return errors.New("storage unavailable")
		}
		return nil
	}
	c.tick(t.Context(), e.info.ID, h)
	require.NotEmpty(t, h.Recoveries)
	assertUnrelatedAdmission(t, e, true)
	c.tick(t.Context(), e.info.ID, h)
	require.Empty(t, h.Recoveries)
	assertUnrelatedAdmission(t, e, false)
	c.tick(t.Context(), e.info.ID, h)
	require.Equal(t, 2, attempts)
}

func TestObserveClearsOnlyMatchingRecovery(t *testing.T) {
	for _, mode := range []string{"static", "hybrid"} {
		t.Run(mode, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			g := portainer.DefaultRuntimeResourcePolicy()
			g.Enabled = true
			c.limits = func(*portainer.Endpoint) (portainer.RuntimeResourcePolicy, error) { return g, nil }
			_, err := c.Request(t.Context(), ep, &Change{Policy: p}, false)
			require.NoError(t, err)
			daemon := e.info.ID
			o, _ := c.hosts.Load(daemon)
			h := o.(*host)
			c.tick(t.Context(), daemon, h)
			pending := func() runtimepolicy.Recovery {
				a, err := runtimepolicy.BeginReplacement(t.Context(), e, g)
				require.NoError(t, err)
				cfg := &container.HostConfig{Resources: e.resources["worker"]}
				a.ReplaceContainer("worker", cfg)
				a.ReserveRollbackMemory(true, cfg)
				require.NoError(t, a.ApplyTo(cfg, maps.Clone(e.items[0].Labels), 1, "worker", "lab", "worker"))
				require.NoError(t, a.ReserveDeployment())
				a.MarkRecoveryPending("", "inspect disconnected")
				a.Close()
				return runtimepolicy.RecoveryRecords(daemon)["worker"]
			}
			first := pending()
			current := pending()
			require.NotEqual(t, first.Operation, current.Operation)
			runtimepolicy.AcknowledgeRecovery(daemon, first)
			require.Equal(t, current, runtimepolicy.RecoveryRecords(daemon)["worker"])
			require.Len(t, h.status(e.info).Recoveries, 1)
			for range 3 {
				c.tick(t.Context(), daemon, h)
				require.Equal(t, "normal", h.sample.Pressure)
				require.Empty(t, runtimepolicy.RecoveryRecords(daemon))
			}
			e.items[0].State = "exited"
			c.tick(t.Context(), daemon, h)
			p.Mode = mode
			_, err = c.Request(t.Context(), ep, &Change{Policy: p, Revision: h.Revision}, false)
			require.NoError(t, err)
			require.Empty(t, e.writes)
		})
	}
}

func TestRecoveryRequiresOriginalNetworksAndNewProcessAfterUnknownStop(t *testing.T) {
	for _, started := range []string{"", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)} {
		_, e, _, _ := fixture(t)
		at := time.Now()
		r := runtimepolicy.Recovery{OriginalID: "worker", Name: "worker", WasRunning: true, StopPending: true, StoppingSince: started, OriginalNetworks: `{"web":"expected"}`, At: at}
		h := &host{saved: saved{Recoveries: map[string]runtimepolicy.Recovery{"worker": r}}}
		item, err := e.ContainerInspect(t.Context(), "worker")
		require.NoError(t, err)
		item.State.StartedAt = started
		s := workloadSnapshot{items: e.items, inspect: func(string) (container.InspectResponse, error) { return item, nil }}
		check := func() error { return checkRecoveries(h, e.info.ID, s, at.Add(time.Minute)) }
		require.ErrorIs(t, check(), errRecovery)
		item.NetworkSettings = &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{"web": {NetworkID: "expected"}}}
		require.ErrorIs(t, check(), errRecovery)
		item.State.StartedAt = at.Add(time.Second).UTC().Format(time.RFC3339Nano)
		item.NetworkSettings.Networks["web"].NetworkID = "unrelated"
		require.ErrorIs(t, check(), errRecovery)
		item.NetworkSettings.Networks["web"].NetworkID = "expected"
		// Process and networks match, but the immutable allocation still
		// needs a real host capacity before it can be trusted.
		require.ErrorIs(t, check(), errRecovery)
		s.info = e.info
		require.NoError(t, check())
		require.Empty(t, h.Recoveries)
	}
}

func TestRollbackPendingRequiresHealthyHostSample(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	measure(t, c, e, h, p.Samples)
	require.True(t, h.status(e.info).CanRollback)
	require.False(t, h.status(e.info).RollbackPending)
	h.sample.At = time.Now().Add(-time.Hour)
	s, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision}, true)
	require.NoError(t, err)
	require.Equal(t, "observe", s.Policy.Mode)
	require.True(t, s.CanRollback)
	require.True(t, s.RollbackPending)
	require.NotNil(t, s.Recoveries)
	require.Empty(t, s.Recoveries)
}

// Complete a verification-only cycle for tests that do not run the planner.
func checkRecoveries(h *host, daemon string, snapshot workloadSnapshot, at time.Time) error {
	if err := snapshot.checkRecoveries(h, daemon, at); err != nil {
		return err
	}
	c := Controller{save: func(string, saved) error { return nil }}
	return c.finishRecoveries(daemon, h, snapshot)
}
