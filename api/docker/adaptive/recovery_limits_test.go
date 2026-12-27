package adaptive

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestRecoverySurvivorRequiresVerifiedAllocation(t *testing.T) {
	for _, mode := range []string{"static", "hybrid"} {
		for _, tc := range []struct {
			name  string
			alter func(*container.Resources, map[string]string)
		}{
			{"missing label", func(_ *container.Resources, m map[string]string) { delete(m, runtimepolicy.Label) }},
			{"invalid label", func(_ *container.Resources, m map[string]string) { m[runtimepolicy.Label] = "invalid" }},
			{"RAM unlimited", func(r *container.Resources, _ map[string]string) { r.Memory = 0 }},
			{"RAM above label", func(r *container.Resources, _ map[string]string) { r.Memory = 6009 << 20; r.MemorySwap = r.Memory }},
			{"CPU unlimited", func(r *container.Resources, _ map[string]string) { r.NanoCPUs = 0 }},
			{"quota above label", func(r *container.Resources, _ map[string]string) {
				r.NanoCPUs = 0
				r.CPUQuota = 50001
				r.CPUPeriod = 100000
			}},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				c, e, ep, p := fixture(t)
				addManagedJob(e)
				p.CPUWeights, p.MemoryReservation = false, false
				h := activate(t, c, e, ep, p)
				if mode == "static" {
					p.Mode = mode
					_, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
					require.NoError(t, err)
				}
				e.usage.CPU.Used = resourcemetrics.Number(.1)
				measure(t, c, e, h, p.Samples)
				simulateRecreate(t, e, h, "cleanup")
				// The predecessor disappears. The replacement still has
				// its original name and ID, but its limits no longer fit.
				e.items = append(e.items[:len(e.items)-2], e.items[len(e.items)-1])
				job := &e.items[len(e.items)-1]
				before, labels := e.resources["new"], maps.Clone(job.Labels)
				changed := before
				tc.alter(&changed, job.Labels)
				e.resources["new"] = changed
				measure(t, c, e, h, 2)
				assertUnrelatedAdmission(t, e, true)
				require.True(t, h.Recoveries["job"].CleanupPending)
				require.Contains(t, runtimepolicy.RecoveryRecords(e.info.ID), "job")
				require.Empty(t, e.writes)
				job.Labels = labels
				e.resources["new"] = before
				c.tick(t.Context(), e.info.ID, h)
				require.Empty(t, h.Recoveries)
				require.Empty(t, runtimepolicy.RecoveryRecords(e.info.ID))
				assertUnrelatedAdmission(t, e, false)
			})
		}
	}
}

func TestRecoveryOriginalRequiresVerifiedAllocation(t *testing.T) {
	c, e, ep, p := fixture(t)
	addManagedJob(e)
	h := activate(t, c, e, ep, p)
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, p.Samples)
	h.Recoveries = map[string]runtimepolicy.Recovery{"job": {OriginalID: "job", Name: "job", WasRunning: true, At: time.Now().Add(-time.Minute)}}
	old := e.resources["job"]
	drift := old
	drift.NanoCPUs++
	e.resources["job"] = drift
	c.tick(t.Context(), e.info.ID, h)
	assertUnrelatedAdmission(t, e, true)
	require.Contains(t, h.Recoveries, "job")
	e.resources["job"] = old
	c.tick(t.Context(), e.info.ID, h)
	assertUnrelatedAdmission(t, e, false)
	require.Empty(t, h.Recoveries)
}

type conflictingRecoveryEngine struct {
	cleanupEngine
	reads  int
	change func(*container.InspectResponse)
}

func (e *conflictingRecoveryEngine) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	v, err := e.cleanupEngine.ContainerInspect(ctx, id)
	if err == nil && id == "new" {
		e.reads++
		if e.reads == 2 {
			if e.change == nil {
				return container.InspectResponse{}, errors.New("unavailable")
			}
			e.change(&v)
		}
	}
	return v, err
}

func TestRecoveryRejectsConflictingInventory(t *testing.T) {
	for _, outcome := range []string{"cleanup", "unknown"} {
		for _, tc := range []struct {
			name   string
			change func(*container.InspectResponse)
		}{
			{"inspect error", nil},
			{"restarting", func(v *container.InspectResponse) {
				v.State.Restarting = true
				v.State.Status = "restarting"
			}},
			{"new process", func(v *container.InspectResponse) {
				v.State.StartedAt = time.Now().UTC().Format(time.RFC3339Nano)
			}},
			{"different ID", func(v *container.InspectResponse) { v.ID = "other" }},
			{"different name", func(v *container.InspectResponse) { v.Name = "/changed" }},
			{"different label", func(v *container.InspectResponse) { v.Config.Labels = nil }},
			{"over label", func(v *container.InspectResponse) { v.HostConfig.Memory++ }},
			{"no CPU ceiling", func(v *container.InspectResponse) { v.HostConfig.NanoCPUs = 0 }},
			{"no RAM ceiling", func(v *container.InspectResponse) { v.HostConfig.Memory = 0 }},
		} {
			t.Run(outcome+"/"+tc.name, func(t *testing.T) {
				c, e, ep, p := fixture(t)
				p.CPUWeights, p.MemoryReservation = false, false
				addManagedJob(e)
				h := activate(t, c, e, ep, p)
				e.usage.CPU.Used = resourcemetrics.Number(.1)
				measure(t, c, e, h, p.Samples)
				simulateRecreate(t, e, h, outcome)
				if outcome == "cleanup" {
					// The last inventory had a healthy pair and let other
					// workloads through. That gate cannot remain valid.
					c.open = func(*portainer.Endpoint) (engine, error) { return cleanupEngine{e}, nil }
					c.tick(t.Context(), e.info.ID, h)
					assertUnrelatedAdmission(t, e, false)
				}
				cli := &conflictingRecoveryEngine{cleanupEngine: cleanupEngine{e}, change: tc.change}
				c.open = func(*portainer.Endpoint) (engine, error) { return cli, nil }
				var transfers int
				c.handoff = func(portainer.EndpointID, string, string) error {
					transfers++
					return nil
				}
				if outcome == "cleanup" {
					// Even before tick handles the error, a caller acquiring
					// the released daemon lock must see unavailable.
					require.ErrorIs(t, c.sample(t.Context(), e.info.ID, h), errRecovery)
				} else {
					c.tick(t.Context(), e.info.ID, h)
				}
				require.Equal(t, 2, cli.reads)
				assertUnrelatedAdmission(t, e, true)
				require.Contains(t, h.Recoveries, "job")
				require.Contains(t, runtimepolicy.RecoveryRecords(e.info.ID), "job")
				require.Empty(t, h.heldIDs)
				require.Zero(t, transfers)
				c.tick(t.Context(), e.info.ID, h)
				require.Equal(t, 4, cli.reads, "reuse the verified planning read for this inventory")
				assertUnrelatedAdmission(t, e, false)
				if outcome == "cleanup" {
					require.EqualValues(t, 1024, h.heldMiB)
					require.True(t, h.heldIDs["new"] && h.heldIDs["job"])
					require.Zero(t, transfers)
				} else {
					require.Empty(t, h.Recoveries)
					require.Equal(t, 1, transfers)
				}
			})
		}
	}
}

func TestSurvivorRecoveryAfterRestartAndObserve(t *testing.T) {
	c, e, ep, p := fixture(t)
	p.CPUWeights, p.MemoryReservation = false, false
	addManagedJob(e)
	var disk []byte
	c.save = func(_ string, data saved) error {
		var err error
		disk, err = json.Marshal(data)
		return err
	}
	h := activate(t, c, e, ep, p)
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, p.Samples)
	simulateRecreate(t, e, h, "unknown")
	limits := e.resources["new"]
	limits.Memory = 0
	e.resources["new"] = limits

	// Only the durable receipt survives a server restart.
	runtimepolicy.RemoveGate(e.info.ID)
	var restored saved
	require.NoError(t, json.Unmarshal(disk, &restored))
	h = &host{saved: restored, enforcedSince: time.Now()}
	c.hosts.Store(e.info.ID, h)
	runtimepolicy.SetGate(e.info.ID, h.Policy, time.Time{}, "unavailable", 0)
	var transfers int
	c.handoff = func(portainer.EndpointID, string, string) error {
		transfers++
		return nil
	}
	c.tick(t.Context(), e.info.ID, h)
	assertUnrelatedAdmission(t, e, true)
	require.Zero(t, transfers)

	p.Mode = "observe"
	_, err := c.Request(t.Context(), ep, &Change{Revision: h.Revision, Policy: p}, false)
	require.NoError(t, err)
	c.tick(t.Context(), e.info.ID, h)
	status := h.status(e.info)
	require.Len(t, status.Recoveries, 1)
	require.False(t, status.Recoveries[0].BlocksAdmissions)
	require.Zero(t, transfers)
	a, err := runtimepolicy.BeginCreate(t.Context(), e, portainer.DefaultRuntimeResourcePolicy())
	require.NoError(t, err)
	if a != nil {
		require.True(t, a.TrackingOnly())
		a.Close()
	}
	// A lower finite quota is safe, even when Docker uses CFS.
	limits.Memory = 256 << 20
	limits.MemorySwap = limits.Memory
	limits.NanoCPUs, limits.CPUQuota, limits.CPUPeriod = 0, 25000, 100000
	e.resources["new"] = limits
	measure(t, c, e, h, 2)
	require.Empty(t, h.Recoveries)
	require.Equal(t, 1, transfers)
	require.Empty(t, e.writes)
}

func TestRecoveredUnlabelledOriginalCanResume(t *testing.T) {
	for _, adopt := range []bool{true, false} {
		c, e, ep, p := fixture(t)
		e.resources["legacy"] = container.Resources{Memory: 512 << 20, NanoCPUs: 500000000}
		p.Rules = []runtimepolicy.Rule{{Scope: "container", Target: "legacy", Adopt: adopt, Priority: "normal"}}
		h := activate(t, c, e, ep, p)
		e.usage.CPU.Used = resourcemetrics.Number(.1)
		h.Recoveries = map[string]runtimepolicy.Recovery{"legacy": {
			OriginalID: "legacy", Name: "legacy", WasRunning: true, Adopted: adopt, StopPending: true,
			At: time.Now().Add(-2 * time.Hour), StoppingSince: time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339Nano),
		}}
		if adopt {
			r := h.Recoveries["legacy"]
			r.StopPending = false
			h.Recoveries["legacy"] = r
			offline := workloadSnapshot{info: e.info, items: e.items, inspect: func(string) (container.InspectResponse, error) {
				return container.InspectResponse{}, errors.New("inspect unavailable")
			}}
			require.ErrorIs(t, checkRecoveries(h, e.info.ID, offline, time.Now()), errRecovery)
			require.Contains(t, h.Recoveries, "legacy")
		}
		c.tick(t.Context(), e.info.ID, h)
		require.Empty(t, h.Recoveries)
		assertUnrelatedAdmission(t, e, false)
		runtimepolicy.RemoveGate(e.info.ID)
	}
}
