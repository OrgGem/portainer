package adaptive

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/memorypriority"
	"github.com/stretchr/testify/require"
)

type memoryEngine struct {
	*testEngine
	disabled                            map[string]bool
	signals                             []string
	ignoreTerm, ignoreRestart, replaced bool
}

func (e *memoryEngine) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	v, err := e.testEngine.ContainerInspect(ctx, id)
	if err != nil {
		return v, err
	}
	v.HostConfig.RestartPolicy.Name = "always"
	if e.disabled[id] {
		v.HostConfig.RestartPolicy.Name = "no"
	}
	v.State.Pid = 123
	if e.replaced && e.disabled[id] {
		v.State.Pid++
	}
	v.State.Status = container.StateRunning
	for _, item := range e.items {
		if id == item.ID && item.State == "exited" {
			v.State.Running = false
			v.State.Status = container.StateExited
		}
	}
	return v, nil
}
func (e *memoryEngine) ContainerUpdate(ctx context.Context, id string, cfg container.UpdateConfig) (container.UpdateResponse, error) {
	if cfg.RestartPolicy.Name == "no" {
		if !runtimepolicy.IsQuarantined(e.info.ID, id) {
			panic("restart disabled before durable intent")
		}
		e.writes = append(e.writes, id)
		if !e.ignoreRestart {
			e.disabled[id] = true
		}
		return container.UpdateResponse{}, nil
	}
	return e.testEngine.ContainerUpdate(ctx, id, cfg)
}
func (e *memoryEngine) ContainerKill(_ context.Context, id, signal string) error {
	if signal != "SIGTERM" || !e.disabled[id] || !runtimepolicy.IsQuarantined(e.info.ID, id) {
		panic("unsafe signal")
	}
	e.signals = append(e.signals, id)
	if e.ignoreTerm {
		return errors.New("lost response")
	}
	for i, v := range e.items {
		if v.ID == id {
			e.items[i].State = "exited"
		}
	}
	return nil
}

func memoryRule(name, tier string) memorypriority.Rule {
	return memorypriority.Rule{Target: memorypriority.Target{Scope: "container", Value: name}, Tier: tier}
}
func stopPolicy() memorypriority.Policy {
	return memorypriority.Policy{Mode: "observe", ThresholdsMiB: memorypriority.Thresholds{Standard: 2048, Priority: 1024, LastResort: 512, RecoverAbove: 2500}, RecoveryStableSeconds: 60,
		KeepOrder: []memorypriority.Rule{memoryRule("portainer-agent", "locked"), memoryRule("collector", "lastResort"), memoryRule("worker", "standard"), memoryRule("legacy", "standard")}}
}
func TestMemorySelection(t *testing.T) {
	p := stopPolicy()
	items := []container.Summary{}
	for i := 0; i < 144; i++ {
		n := fmt.Sprintf("item-%03d", i)
		items = append(items, container.Summary{ID: n, Names: []string{"/" + n}, State: "running"})
	}
	for _, v := range []string{"worker", "legacy", "portainer-agent", "collector"} {
		items = append(items, container.Summary{ID: v, Names: []string{"/" + v}, State: "running"})
	}
	inventory := memoryInventory(items, "collector")
	q := map[string]quarantined{}
	pick := func(available int64) string { v, _ := chooseMemoryTarget(p, inventory, available, nil, q); return v.ID }
	require.Empty(t, pick(2049))
	require.Equal(t, "legacy", pick(2048))
	q["legacy"] = quarantined{}
	require.Equal(t, "worker", pick(500))
	q["worker"] = quarantined{}
	require.Empty(t, pick(513))
	require.Equal(t, "collector", pick(512))
	p.KeepOrder[0].Tier = "standard"
	q["collector"] = quarantined{}
	require.Empty(t, pick(0), "Agent must remain protected even when Vector has stopped")
}
func TestMemoryReplicaFloorAndSpecificity(t *testing.T) {
	p := stopPolicy()
	p.KeepOrder = []memorypriority.Rule{
		{Target: memorypriority.Target{Scope: "stack", Value: "app"}, Tier: "priority", MinRunning: 1},
		memoryRule("api-1", "standard")}
	label := map[string]string{"com.docker.compose.project": "app", "com.docker.compose.service": "api"}
	items := []container.Summary{{ID: "1", Names: []string{"/api-1"}, State: "running", Labels: label}, {ID: "2", Names: []string{"/api-2"}, State: "running", Labels: label}, {ID: "3", Names: []string{"/app-web"}, State: "running", Labels: map[string]string{"com.docker.compose.project": "app", "com.docker.compose.service": "web"}}}
	pick := func(collector string) string {
		v, _ := chooseMemoryTarget(p, memoryInventory(items, collector), 1200, nil, nil)
		return v.ID
	}
	require.Equal(t, "1", pick(""))
	for _, s := range []string{"Up 1m (health: starting)", "Up 1m (unhealthy)"} {
		items[1].Status = s
		require.Empty(t, pick(""))
	}
	items[1].Status = "Up 1m (healthy)"
	require.Equal(t, "1", pick("1"))
	p.KeepOrder = p.KeepOrder[:1]
	p.KeepOrder[0].Tier = "standard"
	require.Equal(t, "2", pick("1"), "stack wildcard cannot authorize a registered collector")
	p.KeepOrder[0].Tier = "locked"
	p.KeepOrder = append(p.KeepOrder, memoryRule("api-1", "standard"))
	require.Empty(t, pick(""))
}

type memoryLab struct {
	c      *Controller
	ep     *portainer.Endpoint
	e      *memoryEngine
	h      *host
	change Change
}

func prepareMemory(t *testing.T) *memoryLab {
	t.Helper()
	c, engineBase, ep, p := fixture(t)
	ep.Type = portainer.AgentOnDockerEnvironment
	e := &memoryEngine{testEngine: engineBase, disabled: make(map[string]bool)}
	t.Cleanup(func() { runtimepolicy.SetQuarantines(e.info.ID, nil) })
	c.open = func(*portainer.Endpoint) (engine, error) { return e, nil }
	c.syncMemory = func(_ context.Context, owner *portainer.Endpoint, daemon string, revision int64, policy memorypriority.Policy) error {
		require.Equal(t, ep.ID, owner.ID)
		require.Equal(t, e.info.ID, daemon)
		require.Positive(t, revision)
		return nil
	}
	c.memory = func(context.Context, *portainer.Endpoint) (resourcemetrics.MemorySnapshot, error) {
		return resourcemetrics.MemorySnapshot{Total: e.info.MemTotal, Available: 256 << 20}, nil
	}
	m := stopPolicy()
	p.MemoryProtection = &m
	e.usage.Memory.Used = resourcemetrics.Number(float64(e.info.MemTotal - (256 << 20)))
	_, err := c.Request(t.Context(), ep, &Change{Policy: p}, false)
	require.NoError(t, err)
	obj, _ := c.hosts.Load(e.info.ID)
	h := obj.(*host)
	c.tick(t.Context(), e.info.ID, h)
	require.Equal(t, "legacy", h.protection.NextID)
	require.Empty(t, e.writes)
	require.Empty(t, e.signals)
	p.Mode = "hybrid"
	m.Mode = "enforce"
	require.Equal(t, "observe", h.Policy.MemoryProtection.Mode, "saving must not retain caller-owned pointers")
	change := Change{Revision: h.Revision, Policy: p}
	change.MemoryInventoryToken = h.protection.InventoryToken
	return &memoryLab{c, ep, e, h, change}
}
func (l *memoryLab) arm(t *testing.T) {
	t.Helper()
	_, err := l.c.Request(t.Context(), l.ep, &l.change, false)
	require.NoError(t, err)
}
func (l *memoryLab) sample(t *testing.T) { t.Helper(); l.c.tick(t.Context(), l.e.info.ID, l.h) }
func TestMemoryQuarantineFlow(t *testing.T) {
	l := prepareMemory(t)
	l.arm(t)
	var savedState saved
	l.c.save = func(_ string, v saved) error { savedState = v; return nil }
	for i, id := range []string{"legacy", "worker", "collector"} {
		l.sample(t)
		require.Len(t, l.e.signals, i+1, l.h.protection.Message)
		require.Equal(t, id, l.e.signals[i])
		require.True(t, runtimepolicy.IsQuarantined(l.e.info.ID, id))
		require.Equal(t, "stopped", savedState.MemoryState.Quarantined[id].Phase)
	}
	require.True(t, savedState.MemoryState.Incident)
	require.Equal(t, l.e.signals, l.e.writes)
	require.NotContains(t, l.e.signals, "portainer-agent")
	runtimepolicy.SetQuarantines(l.e.info.ID, nil)
	savedState.MemoryState.publish(l.e.info.ID)
	require.True(t, runtimepolicy.IsQuarantined(l.e.info.ID, "legacy"))
	release := Change{Revision: l.h.Revision, ReleaseID: "legacy"}
	save := l.c.save
	l.c.save = func(string, saved) error { return errors.New("storage offline") }
	_, err := l.c.Request(t.Context(), l.ep, &release, false)
	require.Error(t, err)
	require.True(t, runtimepolicy.IsQuarantined(l.e.info.ID, "legacy"))
	l.c.save = save
	status, err := l.c.Request(t.Context(), l.ep, &release, false)
	require.NoError(t, err)
	require.False(t, runtimepolicy.IsQuarantined(l.e.info.ID, "legacy"))
	require.Len(t, status.MemoryProtection.Quarantines, 2)
	require.Equal(t, "released", savedState.History[0].Action)
	_, err = l.c.Request(t.Context(), l.ep, &release, false)
	require.ErrorIs(t, err, ErrConflict)
	require.Len(t, l.e.writes, 3)
}
func TestMemoryRejectStaleConfirmation(t *testing.T) {
	for _, scenario := range []string{"no inventory", "swap names", "changed", "protected", "collector stack", "unavailable read"} {
		t.Run(scenario, func(t *testing.T) {
			l := prepareMemory(t)
			switch scenario {
			case "no inventory":
				l.change.MemoryInventoryToken = ""
			case "swap names":
				l.e.items[0].Names, l.e.items[3].Names = l.e.items[3].Names, l.e.items[0].Names
				l.sample(t)
			case "changed":
				l.e.items[3].ID = "new-id"
			case "protected":
				l.change.Policy.MemoryProtection.KeepOrder = []memorypriority.Rule{memoryRule("portainer-agent", "standard")}
			case "collector stack":
				l.change.Policy.MemoryProtection.KeepOrder = []memorypriority.Rule{{Target: memorypriority.Target{Scope: "stack", Value: "lab"}, Tier: "standard"}, memoryRule("portainer-agent", "locked")}
				l.change.Policy.MemoryProtection.KeepOrder[0], l.change.Policy.MemoryProtection.KeepOrder[1] = l.change.Policy.MemoryProtection.KeepOrder[1], l.change.Policy.MemoryProtection.KeepOrder[0]
			case "unavailable read":
				l.c.memory = nil
			}
			_, err := l.c.Request(t.Context(), l.ep, &l.change, false)
			require.ErrorIs(t, err, ErrConflict)
			require.Equal(t, "observe", l.h.Policy.Mode)
			require.Empty(t, l.e.writes)
		})
	}
}
func TestMemoryStopFailureHolds(t *testing.T) {
	for _, scenario := range []string{"offline", "bad ack", "replaced", "no journal", "term lost", "restart ignored", "process changed", "recovered", "late recovery", "busy"} {
		t.Run(scenario, func(t *testing.T) {
			l := prepareMemory(t)
			l.arm(t)
			switch scenario {
			case "offline":
				l.e.lost = true
			case "bad ack":
				l.c.syncMemory = func(context.Context, *portainer.Endpoint, string, int64, memorypriority.Policy) error {
					return errors.New("stale agent")
				}
			case "replaced":
				l.e.items[3].ID = "new-id"
			case "no journal":
				l.c.save = func(string, saved) error { return errors.New("read only") }
			case "term lost":
				l.e.ignoreTerm = true
			case "restart ignored":
				l.e.ignoreRestart = true
			case "process changed":
				l.e.replaced = true
			case "recovered", "late recovery":
				reads := 0
				l.c.memory = func(context.Context, *portainer.Endpoint) (resourcemetrics.MemorySnapshot, error) {
					reads++
					m := resourcemetrics.MemorySnapshot{Total: l.e.info.MemTotal, Available: 4 << 30}
					if reads == 1 && scenario == "late recovery" {
						m.Available = 128 << 20
					}
					return m, nil
				}
			case "busy":
				release, err := runtimepolicy.LockHost(t.Context(), l.e.info.ID)
				require.NoError(t, err)
				defer release()
			}
			l.sample(t)
			l.sample(t)
			if scenario == "term lost" {
				require.Equal(t, []string{"legacy"}, l.e.signals)
			} else {
				require.Empty(t, l.e.signals)
			}
			switch scenario {
			case "term lost", "restart ignored", "process changed", "late recovery":
				require.Equal(t, []string{"legacy"}, l.e.writes)
				require.Equal(t, "uncertain", l.h.MemoryState.Quarantined["legacy"].Phase)
				_, err := l.c.Request(t.Context(), l.ep, &Change{Revision: l.h.Revision, ReleaseID: "legacy"}, false)
				require.ErrorIs(t, err, ErrConflict)
			default:
				require.Empty(t, l.e.writes)
			}
		})
	}
}
func TestMemoryRecoveryRequiresStableSamples(t *testing.T) {
	l := prepareMemory(t)
	l.arm(t)
	l.sample(t)
	require.True(t, l.h.protection.Incident)
	l.e.usage.Memory.Used = resourcemetrics.Number(2 << 30)
	l.sample(t)
	require.False(t, l.h.healthySince.IsZero())
	l.e.lost = true
	l.sample(t)
	require.True(t, l.h.healthySince.IsZero())
	l.e.lost = false
	l.sample(t)
	require.True(t, l.h.protection.Incident)
	l.h.healthySince = time.Now().Add(-61 * time.Second)
	l.sample(t)
	require.False(t, l.h.protection.Incident)
	require.True(t, runtimepolicy.IsQuarantined(l.e.info.ID, "legacy"))
	require.Len(t, l.e.signals, 1)
}

func TestMemoryPendingIntentDoesNotReopenGate(t *testing.T) {
	l := prepareMemory(t)
	// The dedicated stop threshold may be higher than the normal RAM reserve.
	l.change.Policy.MemoryProtection.ThresholdsMiB = memorypriority.Thresholds{LastResort: 512, Priority: 2048, Standard: 4096, RecoverAbove: 5120}
	l.arm(t)
	l.e.usage.CPU.Used = resourcemetrics.Number(.1)
	l.e.usage.Memory.Used = resourcemetrics.Number(5 << 30)
	l.h.Changes["legacy"] = checkpoint{Name: "legacy", Pending: &Limits{}}
	l.sample(t)
	require.True(t, l.h.protection.Incident)
	require.Empty(t, l.e.writes)
	admission, err := runtimepolicy.Begin(t.Context(), l.e, portainer.RuntimeResourcePolicy{})
	if admission != nil {
		admission.Close()
	}
	require.ErrorContains(t, err, "unavailable")
}

func TestMemoryBusySiblingAndOneOff(t *testing.T) {
	l := prepareMemory(t)
	l.arm(t)
	lease, err := runtimepolicy.BeginLifecycle(t.Context(), l.e.info.ID, runtimepolicy.Quarantine{ID: "worker"})
	require.NoError(t, err)
	l.sample(t)
	lease.Close()
	require.Empty(t, l.e.signals)
	require.Empty(t, l.e.writes)
	l.sample(t)
	require.Equal(t, []string{"legacy"}, l.e.signals)
	p := stopPolicy()
	p.KeepOrder = []memorypriority.Rule{{Target: memorypriority.Target{Scope: "service", Value: "lab/worker"}, Tier: "standard", MinRunning: 1}}
	l.e.items = append(l.e.items, container.Summary{ID: "one-off", Names: []string{"/job"}, State: "running", Labels: map[string]string{"com.docker.compose.project": "lab", "com.docker.compose.service": "worker", "com.docker.compose.oneoff": "True"}})
	candidate, _ := chooseMemoryTarget(p, memoryInventory(l.e.items, "collector"), 0, nil, nil)
	require.Empty(t, candidate.ID, "compose run is not a serving replica")
}

func TestMemoryRecoveryRevalidatesQuarantine(t *testing.T) {
	l := prepareMemory(t)
	l.arm(t)
	l.e.ignoreTerm = true
	l.sample(t)
	require.Equal(t, "uncertain", l.h.MemoryState.Quarantined["legacy"].Phase)
	l.e.items[3].State = "exited"
	l.sample(t)
	require.Equal(t, "stopped", l.h.MemoryState.Quarantined["legacy"].Phase)
	require.Len(t, l.e.signals, 1)
	// An independent Docker operator restarted it. Never repeatedly signal it.
	l.e.items[3].State = "running"
	l.sample(t)
	l.sample(t)
	require.Len(t, l.e.signals, 1)
	require.Equal(t, "uncertain", l.h.MemoryState.Quarantined["legacy"].Phase)
	observe := l.h.Policy
	observe.Mode = "observe"
	observe.MemoryProtection = nil
	_, err := l.c.Request(t.Context(), l.ep, &Change{Revision: l.h.Revision, Policy: observe}, false)
	require.NoError(t, err)
	require.True(t, runtimepolicy.IsQuarantined(l.e.info.ID, "legacy"))
	_, err = l.c.Request(t.Context(), l.ep, &Change{Revision: l.h.Revision, ReleaseID: "legacy"}, false)
	require.NoError(t, err)
	require.False(t, runtimepolicy.IsQuarantined(l.e.info.ID, "legacy"))
	require.Len(t, l.e.writes, 1)
}

func TestMemoryInheritRetainsRulesAndRevokesAgent(t *testing.T) {
	l := prepareMemory(t)
	l.arm(t)
	l.sample(t)
	mode := ""
	l.c.syncMemory = func(_ context.Context, _ *portainer.Endpoint, _ string, _ int64, m memorypriority.Policy) error {
		mode = m.Mode
		return nil
	}
	p := clonePolicy(l.h.Policy)
	p.Mode = "inherit"
	_, err := l.c.Request(t.Context(), l.ep, &Change{Revision: l.h.Revision, Policy: p}, false)
	require.Error(t, err, "automatic stops require Hybrid")
	p.MemoryProtection.Mode = "observe"
	status, err := l.c.Request(t.Context(), l.ep, &Change{Revision: l.h.Revision, Policy: p}, false)
	require.NoError(t, err)
	require.Equal(t, "disabled", mode)
	require.Equal(t, "disabled", status.MemoryProtection.Sync)
	require.NotEmpty(t, status.Policy.MemoryProtection.KeepOrder)
	require.Empty(t, l.h.MemoryState.Bindings)
	require.True(t, runtimepolicy.IsQuarantined(l.e.info.ID, "legacy"))
}
