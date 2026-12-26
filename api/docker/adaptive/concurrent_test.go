package adaptive

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestConcurrentRollbackAndRecreate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, e, ep, p := fixture(t)
		e.info.ID = t.TempDir() // Do not share daemon locks between virtual clocks.
		defer runtimepolicy.RemoveGate(e.info.ID)
		h := activate(t, c, e, ep, p)
		scheduledSamples(t, c, e, h, p.Samples)
		e.usage.CPU.Used = resourcemetrics.Number(.1)
		scheduledSamples(t, c, e, h, 1)
		require.EqualValues(t, 450000000, e.resources["worker"].NanoCPUs)

		// Recreate holds the daemon lock during inspection. Rollback takes the
		// policy lock first and now needs that same daemon lock.
		a, err := runtimepolicy.BeginReplacement(t.Context(), e, portainer.RuntimeResourcePolicy{})
		require.NoError(t, err)
		require.NotNil(t, a)
		defer a.Close()
		revision := h.Revision
		done := make(chan error, 1)
		go func() {
			_, err := c.Request(t.Context(), ep, &Change{Revision: revision}, true)
			done <- err
		}()
		synctest.Wait()
		// Never wait for the policy lock or choose a new baseline at this point.
		baseline, err := c.RecreateCPU(e.info.ID, "worker", &container.HostConfig{Resources: e.resources["worker"]})
		require.ErrorContains(t, err, "retry")
		require.Zero(t, baseline)
		require.Equal(t, []string{"worker"}, e.writes)
		a.Close()
		require.NoError(t, <-done)

		s, err := c.Request(t.Context(), ep, nil, false)
		require.NoError(t, err)
		require.Equal(t, "observe", s.Policy.Mode)
		require.False(t, s.CanRollback)
		require.EqualValues(t, 500000000, e.resources["worker"].NanoCPUs)
		require.Equal(t, []string{"worker", "worker"}, e.writes)
		release, ok := runtimepolicy.TryLockHost(e.info.ID)
		require.True(t, ok)
		release()
	})
}

func TestConcurrentDeploymentsDuringOwnerHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, e, local, p := fixture(t)
		e.info.ID = t.TempDir()
		defer runtimepolicy.RemoveGate(e.info.ID)
		agent := &portainer.Endpoint{ID: 2, Type: portainer.AgentOnDockerEnvironment}
		c.endpoint = func(id portainer.EndpointID) (*portainer.Endpoint, error) {
			if id == agent.ID {
				return agent, nil
			}
			return local, nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h := activate(t, c, e, local, p)
		e.usage.CPU.Used = resourcemetrics.Number(.1)
		e.usage.Memory.Used = resourcemetrics.Number((8 << 30) - (2700 << 20))
		c.wake = make(chan struct{}, 1)
		time.Sleep(time.Second)
		go c.Run(ctx)
		synctest.Wait()
		require.Equal(t, "normal", h.sample.Pressure)

		// The old worker is still running. Recreating it needs no extra memory
		// on this sample. A separate Compose deployment reserves another 512 MiB.
		e.stats = `{"id":"worker","read":"` + time.Now().UTC().Format(time.RFC3339Nano) + `","memory_stats":{"usage":536870912,"limit":536870912,"stats":{"anon":536870912}}}`
		var global portainer.RuntimeResourcePolicy
		recreate, err := runtimepolicy.BeginReplacement(ctx, e, global)
		require.NoError(t, err)
		require.NotNil(t, recreate)
		defer recreate.Close()
		recreate.ReplaceContainer("worker")
		require.NoError(t, recreate.ApplyTo(&container.HostConfig{Resources: e.resources["worker"]}, map[string]string{}, 1, "worker", "lab", "worker"))
		require.NoError(t, recreate.ReserveDeployment())
		up, err := runtimepolicy.BeginReplacement(ctx, e, global)
		require.NoError(t, err)
		require.NotNil(t, up)
		defer up.Close()
		up.ReplaceService("other", "api")
		require.NoError(t, up.ApplyTo(&container.HostConfig{Resources: container.Resources{Memory: 512 << 20}}, map[string]string{}, 1, "", "other", "api"))
		require.NoError(t, up.ReserveDeployment())
		require.EqualValues(t, 512<<20, runtimepolicy.PendingMemory(e.info.ID, h.sample.At))

		// Transfer ownership while the old worker is stopped and neither
		// replacement is visible. A stale Local save cannot overwrite the owner.
		h.mu.Lock() // Synchronize changes to the fake Docker inventory with Run.
		e.items[0].State = "exited"
		h.mu.Unlock()
		time.Sleep(time.Second)
		rev := h.Revision
		s, err := c.Request(ctx, agent, &Change{Revision: rev, Policy: p}, false)
		require.NoError(t, err)
		require.Equal(t, "observe", s.Policy.Mode)
		// Run may see the wake notification while Request still owns the
		// policy lock. Allow a scheduler tick on the virtual clock, too.
		time.Sleep(3 * time.Second)
		synctest.Wait()
		require.Equal(t, "normal", h.sample.Pressure)
		_, err = c.Request(ctx, local, &Change{Revision: rev}, true)
		require.ErrorIs(t, err, ErrConflict)
		p.Mode = "static"
		s, err = c.Request(ctx, agent, &Change{Revision: s.Revision, Policy: p}, false)
		require.NoError(t, err)
		synctest.Wait()
		_, err = runtimepolicy.Begin(ctx, e, global)
		require.ErrorContains(t, err, "unavailable")
		time.Sleep(31 * time.Second)
		synctest.Wait()
		viaLocal, err := c.Request(ctx, local, nil, false)
		require.NoError(t, err)
		require.Equal(t, int(agent.ID), viaLocal.OwnerID)
		require.Equal(t, s.Revision, viaLocal.Revision)
		require.Equal(t, "normal", viaLocal.Sample.Pressure)

		// 2700 MiB observed minus 20% of 8 GiB reserved for the host leaves
		// enough for two 512 MiB workloads, but not another 256 MiB.
		checkHeld := func() {
			t.Helper()
			a, err := runtimepolicy.Begin(ctx, e, global)
			require.NoError(t, err)
			require.NotNil(t, a)
			defer a.Close()
			require.EqualValues(t, 1024<<20, runtimepolicy.PendingMemory(e.info.ID, viaLocal.Sample.At))
			require.ErrorContains(t, a.Apply(&container.HostConfig{Resources: container.Resources{Memory: 256 << 20}}, map[string]string{}, 1), "minimum available")
		}
		checkHeld()
		up.Commit()
		up.Close()
		checkHeld()
		h.mu.Lock()
		e.items[0].State = "running"
		e.usage.Memory.Used = resourcemetrics.Number((8 << 30) - (2400 << 20))
		h.mu.Unlock()
		recreate.Close() // Failed recreate restarts the original worker.
		checkHeld()
		// The next measurement clears the leases, but the worker can still
		// be warming up. Keep the free-RAM ceiling until a later measurement.
		time.Sleep(32 * time.Second)
		synctest.Wait()
		require.True(t, h.sample.At.After(viaLocal.Sample.At))
		require.Zero(t, runtimepolicy.PendingMemory(e.info.ID, h.sample.At))
		a, err := runtimepolicy.Begin(ctx, e, global)
		require.NoError(t, err)
		require.NotNil(t, a)
		require.ErrorContains(t, a.Apply(&container.HostConfig{Resources: container.Resources{Memory: 256 << 20}}, map[string]string{}, 1), "minimum available")
		a.Close()
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		a, err = runtimepolicy.Begin(ctx, e, global)
		require.NoError(t, err)
		require.NotNil(t, a)
		require.NoError(t, a.Apply(&container.HostConfig{Resources: container.Resources{Memory: 256 << 20}}, map[string]string{}, 1))
		a.Close()
		p.Mode = "observe"
		s, err = c.Request(ctx, local, &Change{Revision: s.Revision, Policy: p}, false)
		require.NoError(t, err)
		require.Equal(t, int(local.ID), s.OwnerID)
		synctest.Wait()
		require.Empty(t, e.writes)
	})
}

// A cached observation can be newer than the last controller tick but older
// than a completed deployment while the host was still in Observe Only.
func TestEnforcementWaitsForPostActivationMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, e, ep, p := fixture(t)
		e.info.ID = t.TempDir()
		defer runtimepolicy.RemoveGate(e.info.ID)
		ctx := t.Context()
		s, err := c.Request(ctx, ep, &Change{Policy: p}, false)
		require.NoError(t, err)
		value, _ := c.hosts.Load(e.info.ID)
		h := value.(*host)
		e.usage.CPU.Used = resourcemetrics.Number(.1)
		c.tick(ctx, e.info.ID, h)
		time.Sleep(5 * time.Second)
		read := c.read
		cached, err := read(ctx, ep, e.info)
		require.NoError(t, err)
		time.Sleep(2 * time.Second)
		p.Mode = "static"
		_, err = c.Request(ctx, ep, &Change{Revision: s.Revision, Policy: p}, false)
		require.NoError(t, err)
		c.read = func(context.Context, *portainer.Endpoint, system.Info) (resourcemetrics.Usage, error) {
			return cached, nil
		}
		c.tick(ctx, e.info.ID, h)
		a, err := runtimepolicy.Begin(ctx, e, portainer.RuntimeResourcePolicy{})
		if a != nil {
			a.Close()
		}
		require.ErrorContains(t, err, "unavailable")
		require.Empty(t, e.writes)
		c.read = read
		time.Sleep(31 * time.Second)
		c.tick(ctx, e.info.ID, h)
		a, err = runtimepolicy.Begin(ctx, e, portainer.RuntimeResourcePolicy{})
		require.NoError(t, err)
		require.NotNil(t, a)
		a.Close()
	})
}
