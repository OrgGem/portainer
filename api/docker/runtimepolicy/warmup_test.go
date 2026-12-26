package runtimepolicy

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func TestStartupBudgetBoundsUnobservedGrowth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, p := host(t), DefaultAdaptivePolicy()
		p.Mode = "hybrid"
		id := t.TempDir()
		d.info.ID = id
		defer RemoveGate(id)
		p.MinAvailableMiB = 2000
		d.items = []container.Summary{servingReplica("before", 1000)}
		time.Sleep(time.Second)
		SetGate(id, p, time.Now(), "elevated", 2400)
		up := replace(t, d, enabled())
		up.ReplaceContainer("before")
		require.NoError(t, up.Apply(&container.HostConfig{}, map[string]string{}, 1))
		require.NoError(t, up.ReserveDeployment())
		d.items = []container.Summary{servingReplica("after", 1000)}
		time.Sleep(time.Second)
		up.Commit()
		up.Close()
		check := func(measured, usable int64) {
			t.Helper()
			at := time.Now()
			require.Equal(t, usable, AvailableForGrowth(id, at, measured))
			SetGate(id, p, at, "normal", measured)
			require.Zero(t, PendingMemory(id, at))
			a := acquire(t, d, enabled())
			require.Equal(t, (usable-2000)*mib, a.freeBytes)
			a.Close()
		}
		time.Sleep(31 * time.Second)
		check(3300, 2400) // 100 MiB touched, 900 MiB can still return.
		a := acquire(t, d, enabled())
		require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "minimum available")
		require.NoError(t, a.Apply(&container.HostConfig{Resources: container.Resources{Memory: 400 * mib}}, map[string]string{}, 1))
		a.Close()
		time.Sleep(31 * time.Second)
		check(2400, 2400) // Don't charge memory once the workload actually uses it.
		check(2200, 2200) // A lower measurement must always win.
		observe := p
		observe.Mode = "observe"
		SetGate(id, observe, time.Time{}, "unavailable", 0)
		time.Sleep(31 * time.Second)
		check(3300, 2400)
		time.Sleep(31 * time.Second)
		check(3300, 3300)
	})
}

func TestStartupBudgetAccountsForConcurrentDeployments(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, p := host(t), DefaultAdaptivePolicy()
		p.Mode = "hybrid"
		id := t.TempDir()
		d.info.ID = id
		defer RemoveGate(id)
		SetGate(id, p, time.Now(), "normal", 5000)
		var pending []*Admission
		for range 2 {
			a, err := BeginCreate(t.Context(), d, enabled())
			require.NoError(t, err)
			require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
			require.NoError(t, a.ReserveDeployment())
			pending = append(pending, a)
		}
		for _, a := range pending {
			a.Commit()
			a.Close()
		}
		time.Sleep(31 * time.Second)
		SetGate(id, p, time.Now(), "normal", 4900)
		a := acquire(t, d, enabled())
		require.EqualValues(t, 1000*mib, a.freeBytes)
		require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
		require.NoError(t, a.ReserveDeployment())
		a.Commit()
		a.Close()
		time.Sleep(31 * time.Second)
		require.EqualValues(t, 2000, AvailableForGrowth(id, time.Now(), 4900))
		require.EqualValues(t, 4900, AvailableForGrowth("other", time.Now(), 4900))
	})
}
