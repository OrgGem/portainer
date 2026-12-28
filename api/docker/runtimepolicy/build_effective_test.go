package runtimepolicy

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/stretchr/testify/require"
)

func TestDaemonBuildPlanReadsOnlyTheEnforcingHost(t *testing.T) {
	d, p := enforcing(t)
	global := portainer.DefaultComposeBuildPolicy()
	global.MemoryBasis, global.MemoryPercent, global.MaxConcurrentBuilds = portainer.ComposeBuildMemoryBasisAvailable, 70, 4
	p.Overrides = Overrides{BuildCPUPercent: 18, BuildMemoryPercent: 30, MaxConcurrentBuilds: 2}
	unavailable := errors.New("settings unavailable")
	load := func() (portainer.RuntimeResourcePolicy, error) { return enabled(), nil }
	unreadable := func() (portainer.RuntimeResourcePolicy, error) { return portainer.RuntimeResourcePolicy{}, unavailable }
	for _, mode := range []string{"static", "hybrid", "observe", "inherit"} {
		p.Mode = mode
		SetGate(d.info.ID, p, time.Now(), "normal", 9000)
		other, err := DaemonBuildPlan(d.info.ID+"-other", global, unreadable)
		require.NoError(t, err)
		require.Equal(t, global, other.Build)
		plan, err := DaemonBuildPlan(d.info.ID, global, load)
		require.NoError(t, err)
		_, err = DaemonBuildPlan(d.info.ID, global, unreadable)
		if mode == "observe" || mode == "inherit" {
			require.NoError(t, err)
			require.Equal(t, other, plan)
			continue
		}
		require.ErrorIs(t, err, unavailable)
		require.Equal(t, 18, plan.Build.CPUPercent)
		require.Equal(t, 30, plan.Build.MemoryPercent)
		require.Equal(t, global.MemoryBasis, plan.Build.MemoryBasis)
		require.Equal(t, 2, plan.Build.MaxConcurrentBuilds)
		require.True(t, plan.Runtime.Enabled)
	}
}

func TestBuildShortageSharesOneDeadlineAcrossSamples(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := host(t)
		// The lock channel belongs to this synctest bubble.
		defer hostLocks.Delete(d.info.ID)
		defer RemoveGate(d.info.ID)
		p := DefaultAdaptivePolicy()
		p.Mode = "hybrid"
		publish := func(pressure string, available int64) {
			SetGate(d.info.ID, p, time.Now(), pressure, available)
		}
		publish("normal", 3000)
		start := time.Now()
		result := make(chan error, 1)
		go func() {
			var wait BuildWait
			for {
				release, err := ReserveBuild(t.Context(), d, d.info, enabled(), nano, 2000*mib)
				if err == nil {
					release()
					result <- nil
					return
				}
				if err := wait.Wait(t.Context(), err); err != nil {
					result <- err
					return
				}
			}
		}()
		synctest.Wait()
		release, ok := TryLockHost(d.info.ID)
		require.True(t, ok, "the sampler must be able to publish during a wait")
		release()
		time.Sleep(35 * time.Second)
		publish("high", 9000)
		synctest.Wait()
		time.Sleep(35 * time.Second)
		publish("normal", 500)
		require.ErrorIs(t, <-result, context.DeadlineExceeded)
		require.Equal(t, 90*time.Second, time.Since(start))
		cpu, memory := ActiveBuildBudget(d.info.ID)
		require.Zero(t, cpu)
		require.Zero(t, memory)
	})
}

func TestBuildInvalidCeilingAndStaleMeasurementsAreTerminal(t *testing.T) {
	d, p := enforcing(t)
	for _, tc := range []struct {
		cpu, memory int64
		age         time.Duration
		message     string
	}{
		{4 * nano, 500 * mib, 0, "ceiling"},
		{nano, 9000 * mib, 0, "ceiling"},
		{nano, 500 * mib, 3 * time.Minute, "stale"},
	} {
		SetGate(d.info.ID, p, time.Now().Add(-tc.age), "high", 3000)
		_, err := ReserveBuild(t.Context(), d, d.info, enabled(), tc.cpu, tc.memory)
		require.ErrorContains(t, err, tc.message)
		var shortage *buildShortage
		require.False(t, errors.As(err, &shortage))
	}
}
