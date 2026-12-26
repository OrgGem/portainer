package runtimepolicy

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/stretchr/testify/require"
)

func enforcing(t *testing.T) (*engine, AdaptivePolicy) {
	t.Helper()
	d := host(t)
	p := DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	SetGate(d.info.ID, p, time.Now(), "normal", 9000)
	t.Cleanup(func() { RemoveGate(d.info.ID) })
	return d, p
}

func TestGateOnlyAffectsItsDockerHost(t *testing.T) {
	d, p := enforcing(t)
	disabled := portainer.RuntimeResourcePolicy{}
	other := *d
	other.info.ID += "-separate"
	a, err := Begin(t.Context(), &other, disabled)
	require.NoError(t, err)
	require.Nil(t, a)
	require.NoError(t, CheckUnmanagedBuild(t.Context(), &other))
	require.ErrorContains(t, CheckUnmanagedBuild(t.Context(), d), "managed Compose builder")

	// Even when Settings has never been configured, an enforcing host
	// receives the defaults and tighter per-workload rules.
	p.Rules = []Rule{
		{Scope: "container", Target: "api", Priority: "high", MaxCPUPercent: 8, MaxMemoryPercent: 75},
		{Scope: "service", Target: "app/web", Priority: "normal", MaxMemoryPercent: 3},
	}
	SetGate(d.info.ID, p, time.Now(), "normal", 9000)
	p.Rules[0].MaxCPUPercent = 90 // snapshots must not retain caller-owned slices
	a = acquire(t, d, disabled)
	h := &container.HostConfig{}
	labels := map[string]string{}
	require.NoError(t, a.ApplyTo(h, labels, 1, "/api", "", ""))
	cpu, mem, ok := Allocation(labels)
	require.True(t, ok)
	require.EqualValues(t, 320000000, cpu)
	require.EqualValues(t, 1000*mib, mem)
	h = &container.HostConfig{}
	require.NoError(t, a.ApplyTo(h, labels, 1, "", "app", "web"))
	require.EqualValues(t, 300*mib, h.Memory)
	a.Close()

	for _, mode := range []string{"observe", "inherit"} {
		p.Mode = mode
		SetGate(d.info.ID, p, time.Now(), "critical", 0)
		a, err := Begin(t.Context(), d, disabled)
		require.NoError(t, err)
		require.Nil(t, a)
		require.NoError(t, CheckUnmanagedBuild(t.Context(), d))
		// Observe Only must preserve independent static limits.
		a = acquire(t, d, enabled())
		h = &container.HostConfig{}
		require.NoError(t, a.ApplyTo(h, labels, 1, "", "app", "web"))
		require.EqualValues(t, 1000*mib, h.Memory)
		a.Close()
	}
}

func TestGateFailClosedAndLockRecovery(t *testing.T) {
	d, p := enforcing(t)
	for _, tc := range []struct {
		when     time.Time
		pressure string
		free     int64
		want     string
	}{
		{time.Now(), "critical", 6000, "critical"},
		{time.Now(), "unavailable", 6000, "unavailable"},
		{time.Now(), "normal", 1024, "minimum available"},
		{time.Now().Add(-2 * time.Minute), "normal", 6000, "stale"},
		{time.Now().Add(time.Hour), "normal", 6000, "stale"},
	} {
		SetGate(d.info.ID, p, tc.when, tc.pressure, tc.free)
		a, err := Begin(t.Context(), d, enabled())
		require.ErrorContains(t, err, tc.want)
		require.Nil(t, a)
	}
	p.Mode = "static"
	SetGate(d.info.ID, p, time.Now(), "critical", 6000)
	a := acquire(t, d, enabled())
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	_, err := LockHost(ctx, d.info.ID)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	a.Close()
	a.Close()
	acquire(t, d, enabled()).Close()
}

func TestGateBudgetAndAdoptedWorkloads(t *testing.T) {
	d, p := enforcing(t)
	p.ReserveCPU = 70
	p.ReserveMemory = 70
	SetGate(d.info.ID, p, time.Now(), "normal", 10000, 400_000_000, 1900*mib)
	a := acquire(t, d, enabled())
	require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "CPU budget")
	a.Close()
	SetGate(d.info.ID, p, time.Now(), "normal", 10000, 0, 2100*mib)
	a = acquire(t, d, enabled())
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "memory budget")
	a.Close()

	// Tighter global ceilings still apply on an enforcing host.
	limits := enabled()
	limits.HostCPUPercent = 25
	SetGate(d.info.ID, p, time.Now(), "normal", 10000, 300_000_000, 0)
	a = acquire(t, d, limits)
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "CPU budget")
}

func TestGateFreeMemoryObservationCannotBeSpentTwice(t *testing.T) {
	d, p := enforcing(t)
	when := time.Now().Add(-time.Second)
	// 3500 available - 20% of 10,000 reserved = 1500 left.
	SetGate(d.info.ID, p, when, "normal", 3500)
	a := acquire(t, d, enabled())
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 2), "minimum available")
	a.Close()
	app := map[string]string{}
	a = acquire(t, d, enabled())
	require.NoError(t, a.Apply(&container.HostConfig{}, app, 1))
	inFlightMeasurement := time.Now()
	a.Commit()
	a.Commit()
	a.Close()
	d.items = []container.Summary{{ID: "one", Labels: app, Created: when.Add(-time.Hour).Unix()}}
	// Republishing a config on the same metric must not reset free memory.
	SetGate(d.info.ID, p, when, "normal", 3500)
	// A newer measurement collected before this create completed also
	// cannot credit more memory.
	SetGate(d.info.ID, p, inFlightMeasurement, "normal", 3500)
	a = acquire(t, d, enabled())
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "minimum available")
	require.NoError(t, a.Apply(&container.HostConfig{Resources: container.Resources{Memory: 500 * mib}}, map[string]string{}, 1))
	a.Close()
	SetGate(d.info.ID, p, time.Now(), "normal", 3500)
	a = acquire(t, d, enabled())
	require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
	a.Close()
	p.MinAvailableMiB = 3000
	SetGate(d.info.ID, p, time.Now(), "normal", 3500)
	a = acquire(t, d, enabled())
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "minimum available")
}

func TestGateBuilderSlotSharing(t *testing.T) {
	d, p := enforcing(t)
	reserve := func() func() {
		r, err := ReserveBuild(t.Context(), d, d.info, enabled(), 2*nano, 3000*mib)
		require.NoError(t, err)
		t.Cleanup(r)
		return r
	}
	first, second := reserve(), reserve()
	cpu, mem := ActiveBuildBudget(d.info.ID)
	require.EqualValues(t, 2*nano, cpu)
	require.EqualValues(t, 3000*mib, mem)
	a := acquire(t, d, enabled())
	require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "CPU budget")
	a.Close()
	first()
	first()
	a = acquire(t, d, enabled())
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 2), "CPU budget")
	a.Close()
	second()
	a = acquire(t, d, enabled())
	labels := map[string]string{}
	require.NoError(t, a.Apply(&container.HostConfig{}, labels, 2))
	a.Close()
	d.items = []container.Summary{{Labels: labels}, {Labels: labels}}
	_, err := ReserveBuild(t.Context(), d, d.info, enabled(), 2*nano, 3000*mib)
	require.ErrorContains(t, err, "managed builder exceeds")
	d.items = nil
	SetGate(d.info.ID, p, time.Now(), "normal", 4000)
	_, err = ReserveBuild(t.Context(), d, d.info, enabled(), 2*nano, 3000*mib)
	require.ErrorContains(t, err, "minimum available")
}

func TestGateBuildWaitWakeTimeoutAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := DefaultAdaptivePolicy()
		p.Mode = "hybrid"
		id := t.Name()
		defer RemoveGate(id)
		publish := func(pressure string) {
			SetGate(id, p, time.Now(), pressure, 9000)
		}
		publish("high")
		done := make(chan error, 1)
		go func() {
			done <- WaitBuild(t.Context(), id)
		}()
		synctest.Wait()
		publish("critical")
		synctest.Wait()
		require.Empty(t, done)
		publish("normal")
		require.NoError(t, <-done)
		publish("high")
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			done <- WaitBuild(ctx, id)
		}()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
		start := time.Now()
		go func() {
			done <- WaitBuild(t.Context(), id)
		}()
		synctest.Wait()
		time.Sleep(60 * time.Second)
		publish("high")
		require.ErrorIs(t, <-done, context.DeadlineExceeded)
		require.Equal(t, 90*time.Second, time.Since(start))
	})
}

func TestGateAccountsForBuildAlreadyRunningAtActivation(t *testing.T) {
	d := host(t)
	p := DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	disabled := portainer.RuntimeResourcePolicy{}
	release, err := ReserveBuild(t.Context(), d, d.info, disabled, 3*nano, 1024*mib)
	require.NoError(t, err)
	t.Cleanup(release)
	t.Cleanup(func() { RemoveGate(d.info.ID) })
	SetGate(d.info.ID, p, time.Now(), "normal", 9000)
	a := acquire(t, d, disabled)
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "CPU budget")
	a.Close()
	release()
	a = acquire(t, d, disabled)
	require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
}

func TestGateChargesMinimumAgainstTotalAndActiveMemory(t *testing.T) {
	d, p := enforcing(t)
	p.MinAvailableMiB = 5000
	// Even when the current host is almost idle, the total of all immutable
	// reservations must not exceed 10,000 MiB - 5,000 MiB.
	d.items = []container.Summary{{ID: "old", Labels: map[string]string{Label: allocation{cpu: nano, memory: 4500 * mib}.String()}}}
	SetGate(d.info.ID, p, time.Now(), "normal", 9800)
	a := acquire(t, d, enabled())
	require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "memory budget")
}
