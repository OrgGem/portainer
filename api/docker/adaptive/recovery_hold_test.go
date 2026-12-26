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

func TestLateHandoffWithStoppedOriginal(t *testing.T) {
	for _, tc := range []string{"verified", "both running", "wrong name", "wrong generation", "drift", "not removed"} {
		t.Run(tc, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			addManagedJob(e)
			h := activate(t, c, e, ep, p)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			measure(t, c, e, h, p.Samples)
			simulateRecreate(t, e, h, "handoff")
			c.open = func(*portainer.Endpoint) (engine, error) { return cleanupEngine{e}, nil }
			old := &e.items[len(e.items)-2]
			switch tc {
			case "both running":
				old.State = "running"
			case "wrong name":
				old.Names = []string{"/renamed"}
			case "wrong generation":
				r := h.Recoveries["job"]
				r.Operation = "stale"
				h.Recoveries["job"] = r
			case "drift":
				c.open = func(*portainer.Endpoint) (engine, error) { return e, nil }
			}
			attempts := 0
			c.handoff = func(ep portainer.EndpointID, oldID, newID string) error {
				require.EqualValues(t, 3, ep)
				require.Equal(t, "job", oldID)
				require.Equal(t, "new", newID)
				attempts++
				if attempts == 1 {
					return errors.New("unavailable datastore")
				}
				return nil
			}
			c.tick(t.Context(), e.info.ID, h)
			require.True(t, h.status(e.info).Recoveries[0].HandoffPending)
			assertUnrelatedAdmission(t, e, true)
			if tc != "verified" && tc != "not removed" {
				require.Zero(t, attempts)
				return
			}
			c.tick(t.Context(), e.info.ID, h)
			require.Equal(t, 2, attempts)
			require.True(t, h.Recoveries["job"].CleanupPending)
			require.False(t, h.status(e.info).Recoveries[0].HandoffPending)
			require.EqualValues(t, 1024, h.heldMiB)
			assertUnrelatedAdmission(t, e, false)
			if tc == "verified" {
				e.items = append(e.items[:len(e.items)-2], e.items[len(e.items)-1])
			}
			c.tick(t.Context(), e.info.ID, h)
			require.Equal(t, 2, attempts)
			require.Equal(t, tc == "verified", len(h.Recoveries) == 0)
		})
	}
}

// Model the actual state reported by Docker while a restart is in flight.
// testEngine normally assigns a fresh StartedAt on every inspection.
type holdingEngine struct {
	*testEngine
	started string
}

func (e *holdingEngine) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	v, err := e.testEngine.ContainerInspect(ctx, id)
	if err == nil && id == "job" {
		state := e.items[len(e.items)-1].State
		v.State = &container.State{StartedAt: e.started, Running: state == "running" || state == "restarting", Restarting: state == "restarting", Status: state}
		v.Config.Image = "alpine:3.20"
		v.NetworkSettings = &container.NetworkSettings{}
	}
	return v, err
}

func TestStopHoldRequiresFiniteProofAcrossReload(t *testing.T) {
	for _, tc := range []string{"running", "restarting", "exited", "over CPU", "unlimited RAM", "unlabelled"} {
		t.Run(tc, func(t *testing.T) {
			c, base, ep, p := fixture(t)
			e := &holdingEngine{base, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)}
			c.open = func(*portainer.Endpoint) (engine, error) { return e, nil }
			var disk []byte
			c.save = func(_ string, s saved) error { var err error; disk, err = json.Marshal(s); return err }
			addManagedJob(base)
			h := activate(t, c, base, ep, p)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			measure(t, c, base, h, p.Samples)
			a, err := runtimepolicy.BeginReplacement(t.Context(), e, portainer.DefaultRuntimeResourcePolicy())
			require.NoError(t, err)
			defer a.Close()
			cfg := &container.HostConfig{Resources: e.resources["job"]}
			a.ReplaceContainer("job", cfg)
			a.ReserveRollbackMemory(true, cfg)
			job := &e.items[len(e.items)-1]
			require.NoError(t, a.ApplyTo(cfg, maps.Clone(job.Labels), 1, "job", "", ""))
			require.NoError(t, a.ReserveDeployment())
			require.NoError(t, a.VerifyBeforeStop(e.started))
			a.MarkStopPending(e.started, "Stop outcome unknown")
			a.Close()
			assertUnrelatedAdmission(t, base, true)
			block := true
			limits := e.resources["job"]
			switch tc {
			case "over CPU":
				limits.NanoCPUs++
			case "unlimited RAM":
				limits.Memory = 0
			case "unlabelled":
				delete(job.Labels, runtimepolicy.Label)
			default:
				job.State = tc
				block = false
			}
			e.resources["job"] = limits
			// This restart happened before the pending Stop. It may not
			// acknowledge the receipt, even though it is newer than StartedAt.
			e.started = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
			check := func() {
				measure(t, c, base, h, 2)
				assertUnrelatedAdmission(t, base, block)
				status := h.status(e.info)
				require.Len(t, status.Recoveries, 1)
				require.True(t, status.Recoveries[0].StopPending)
				require.Equal(t, block, status.Recoveries[0].BlocksAdmissions)
				require.Equal(t, !block, h.heldIDs["job"])
				if !block {
					require.EqualValues(t, 512, h.heldMiB)
				}
			}
			check()
			runtimepolicy.RemoveGate(e.info.ID)
			var restored saved
			require.NoError(t, json.Unmarshal(disk, &restored))
			h = &host{saved: restored, enforcedSince: time.Now()}
			c.hosts.Store(e.info.ID, h)
			runtimepolicy.SetGate(e.info.ID, h.Policy, time.Time{}, "unavailable", 0)
			check()
			if block {
				return
			}
			job.State = "running"
			e.started = time.Now().UTC().Format(time.RFC3339Nano)
			measure(t, c, base, h, 1)
			require.Empty(t, h.Recoveries)
			require.Zero(t, h.heldMiB)
			require.Empty(t, h.heldIDs)
		})
	}
}

func TestFreshMemoryRetainsRecoveryHold(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := &host{saved: saved{Owner: ep.ID, Policy: p}, heldMiB: 512}
	var available int64 = 700 << 20
	c.memory = func(context.Context, *portainer.Endpoint) (resourcemetrics.MemorySnapshot, error) {
		return resourcemetrics.MemorySnapshot{Total: e.info.MemTotal, Available: available}, nil
	}
	meta := c.gateContext(e.info.ID, h, e.info.MemTotal)
	h.heldMiB = 0
	m, err := meta.ReadMemory(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 188<<20, m)
	available = 480 << 20
	m, err = meta.ReadMemory(t.Context())
	require.NoError(t, err)
	require.Zero(t, m)
}
