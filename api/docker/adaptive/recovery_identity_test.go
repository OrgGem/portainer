package adaptive

import (
	"context"
	"errors"
	"maps"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestRecreateRollbackKeepsIDUntilVerified(t *testing.T) {
	for _, mode := range []string{"static", "hybrid"} {
		for _, name := range []string{"job-0", "job-0-old"} {
			t.Run(mode+"/"+name, func(t *testing.T) {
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
					require.Equal(t, mode, h.Policy.Mode)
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
					require.NoError(t, up.ReserveDeployment())
					e.items[0].State = "exited"
					e.items[0].Names = []string{"/job-0-old"}
					scheduledSamples(t, c, e, h, 1)
					e.items[0].State = "running"
					e.items[0].Names = []string{"/" + name}
					up.Close()
					for _, phase := range []string{"after-close", "next-sample"} {
						if phase == "next-sample" {
							time.Sleep(31 * time.Second)
							measure(t, c, e, h, 1)
						}
						extra, err := runtimepolicy.BeginCreate(t.Context(), e, global)
						if name == "job-0-old" && phase == "next-sample" {
							require.ErrorContains(t, err, "unavailable")
							require.Contains(t, h.message, "Recreate recovery pending")
							e.items[0].Names = []string{"/job-0"}
							scheduledSamples(t, c, e, h, 1)
							extra, err = runtimepolicy.BeginCreate(t.Context(), e, global)
						}
						require.NoError(t, err)
						err = extra.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "other", "", "")
						require.ErrorContains(t, err, "CPU")
						extra.Close()
					}
				})
			})
		}
	}
}

func TestRecreatePersistsBeforeStopAndDefersPolicyAtStart(t *testing.T) {
	c, e, ep, p := fixture(t)
	p.CPUWeights, p.MemoryReservation = false, false
	adoptedWorkers(e, 1, nanoPerCPU)
	p.Rules = []runtimepolicy.Rule{{Scope: "container", Target: "job-0", Priority: "normal", Adopt: true}}
	h := activate(t, c, e, ep, p)
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, p.Samples)
	a, err := runtimepolicy.BeginReplacement(t.Context(), e, portainer.DefaultRuntimeResourcePolicy())
	require.NoError(t, err)
	defer a.Close()
	cfg := &container.HostConfig{Resources: e.resources["job-0"]}
	a.ReplaceContainer("job-0", cfg)
	a.ReserveRollbackMemory(true, cfg)
	require.NoError(t, a.ApplyTo(cfg, map[string]string{}, 1, "job-0", "demo", ""))
	require.NoError(t, a.ReserveDeployment())
	c.save = func(string, saved) error { return errors.New("storage offline") }
	require.ErrorContains(t, a.VerifyReplacement(), "persist")
	require.Empty(t, h.Recoveries)
	var disk saved
	c.save = func(_ string, v saved) error { disk = v; disk.Recoveries = maps.Clone(v.Recoveries); return nil }
	require.NoError(t, a.VerifyReplacement())
	require.Equal(t, "job-0", disk.Recoveries["job-0"].Name)
	a.CommitReplacement("new")
	require.NoError(t, a.VerifyReplacement())
	require.Equal(t, "new", disk.Recoveries["job-0"].ReplacementID)
	p.Mode = "static"
	_, err = c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
	require.ErrorIs(t, err, ErrConflict)
	a.MarkRecoveryPending("new", "cannot verify the replacement after Start")
	a.Close()
	require.NotEmpty(t, disk.Recoveries["job-0"].Reason)
	require.Contains(t, h.status(e.info).Message, "Recreate recovery pending")
	// Simulate restart: no in-process reservations or pending operations.
	runtimepolicy.RemoveGate(e.info.ID)
	restored := &host{saved: disk}
	e.items[0].Names = []string{"/job-0-old"}
	snapshot := workloadSnapshot{items: e.items}
	require.ErrorIs(t, checkRecoveries(restored, e.info.ID, snapshot, time.Now().Add(time.Second)), errRecovery)
	require.Contains(t, restored.Recoveries, "job-0")
	e.items[0].Names = []string{"/job-0"}
	snapshot.items = append(snapshot.items, container.Summary{ID: "new", State: "running"})
	require.ErrorIs(t, checkRecoveries(restored, e.info.ID, snapshot, time.Now().Add(time.Second)), errRecovery)
	snapshot.items = snapshot.items[:1]
	snapshot.items[0].State = "exited"
	require.ErrorIs(t, checkRecoveries(restored, e.info.ID, snapshot, time.Now().Add(time.Second)), errRecovery)
	snapshot.items[0].State = "running"
	rules := restored.Policy.Rules
	restored.Policy.Rules = nil
	require.ErrorIs(t, checkRecoveries(restored, e.info.ID, snapshot, time.Now().Add(time.Second)), errRecovery)
	restored.Policy.Rules = rules
	require.ErrorIs(t, checkRecoveries(restored, e.info.ID, snapshot, time.Now().Add(time.Second)), errRecovery)
	require.Contains(t, restored.Recoveries, "job-0")
	snapshot.inspect = func(id string) (container.InspectResponse, error) {
		return e.ContainerInspect(t.Context(), id)
	}
	require.NoError(t, checkRecoveries(restored, e.info.ID, snapshot, time.Now().Add(time.Second)))
	require.Empty(t, restored.Recoveries)
}

func TestAdmissionUsesOwnerAndRejectsInconsistentHostMemory(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := &host{saved: saved{Owner: ep.ID, Policy: p, Revision: 7}}
	s := resourcemetrics.MemorySnapshot{Total: e.info.MemTotal, Available: 1024}
	c.memory = func(_ context.Context, owner *portainer.Endpoint) (resourcemetrics.MemorySnapshot, error) {
		require.Equal(t, ep.ID, owner.ID)
		return s, nil
	}
	g := c.gateContext(e.info.ID, h, e.info.MemTotal)
	require.EqualValues(t, 7, g.Revision)
	n, err := g.ReadMemory(t.Context())
	require.NoError(t, err)
	require.Equal(t, s.Available, n)
	s.Total /= 2
	_, err = g.ReadMemory(t.Context())
	require.ErrorContains(t, err, "cannot verify host memory")
	s.Total = e.info.MemTotal
	s.Available = s.Total + 1
	_, err = g.ReadMemory(t.Context())
	require.ErrorContains(t, err, "cannot verify host memory")
}
