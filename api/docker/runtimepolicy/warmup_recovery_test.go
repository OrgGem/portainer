package runtimepolicy

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func TestStartupRecoveryAfterUnavailableGate(t *testing.T) {
	for _, mode := range []string{"static", "hybrid"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, p := host(t), DefaultAdaptivePolicy()
				id := t.TempDir()
				d.info.ID, p.Mode = id, mode
				defer RemoveGate(id)
				initial := time.Now()
				SetGate(id, p, initial, "normal", 9000)
				reserve := func() *Admission {
					a, err := BeginCreate(t.Context(), d, enabled())
					require.NoError(t, err)
					t.Cleanup(a.Close)
					require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
					require.NoError(t, a.ReserveDeployment())
					return a
				}
				first, second := reserve(), reserve()
				time.Sleep(time.Second)
				first.Commit()
				first.Close()

				// A failed poll, followed by a policy save while the second
				// request is still open. No new request may use old metrics.
				time.Sleep(31 * time.Second)
				SetGate(id, p, time.Time{}, "unavailable", 0)
				p.MinAvailableMiB = 2500
				SetGate(id, p, time.Time{}, "unavailable", 0)
				second.Commit()
				second.Close()
				second.Close()
				committed := time.Now()
				_, err := BeginCreate(t.Context(), d, enabled())
				require.ErrorContains(t, err, "unavailable")
				require.EqualValues(t, 2000*mib, PendingMemory(id, initial))

				check := func(measured, usable int64) {
					t.Helper()
					at := time.Now()
					require.EqualValues(t, usable, AvailableForGrowth(id, at, measured))
					SetGate(id, p, at, "normal", measured)
					require.Zero(t, PendingMemory(id, at))
					a := acquire(t, d, enabled())
					defer a.Close()
					require.EqualValues(t, (usable-2500)*mib, a.freeBytes)
					require.NoError(t, a.Apply(&container.HostConfig{Resources: container.Resources{Memory: 100 * mib}}, map[string]string{}, 1))
				}
				time.Sleep(31 * time.Second)
				check(9000, 7000)
				time.Sleep(31 * time.Second)
				check(6600, 6600) // measured usage already reflects both charges
				time.Sleep(31 * time.Second)
				check(9000, 7000)
				last := time.Now()
				time.Sleep(31 * time.Second)
				require.EqualValues(t, 7000, AvailableForGrowth(id, last, 9000), "elapsed time alone must not release an older sample")
				require.True(t, time.Now().After(committed.Add(startupWindow)))
				check(9000, 9000)
			})
		})
	}
}

func TestStartupRecoveryPreservesReplacementCredit(t *testing.T) {
	for _, pause := range []string{"unavailable", "observe", "resume-before-close", "measured-zero"} {
		t.Run(pause, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, p := host(t), DefaultAdaptivePolicy()
				id := t.TempDir()
				d.info.ID, p.Mode = id, "hybrid"
				defer RemoveGate(id)
				d.items = []container.Summary{servingReplica("old", 800)}
				SetGate(id, p, time.Now(), "normal", 2400)
				a := replace(t, d, enabled())
				a.ReplaceContainer("old")
				require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
				require.EqualValues(t, 200*mib, a.requested)
				require.NoError(t, a.ReserveDeployment())

				time.Sleep(31 * time.Second)
				gap := time.Now()
				d.items[0].State = "exited"
				switch pause {
				case "measured-zero":
					SetGate(id, p, gap, "critical", 0)
				case "observe", "resume-before-close":
					observe := p
					observe.Mode = "observe"
					SetGate(id, observe, time.Time{}, "unavailable", 0)
					require.Nil(t, currentGate(id))
					if pause == "resume-before-close" {
						SetGate(id, p, time.Time{}, "unavailable", 0)
					}
				default:
					SetGate(id, p, time.Time{}, "unavailable", 0)
				}
				time.Sleep(time.Second)
				a.Commit()
				a.Close()
				SetGate(id, p, time.Time{}, "unavailable", 0)
				require.EqualValues(t, 1000*mib, PendingMemory(id, gap), "a sample from the gap must cover the full replacement")
				time.Sleep(31 * time.Second)
				got := AvailableForGrowth(id, time.Now(), 3200)
				if pause == "measured-zero" {
					require.Zero(t, got, "zero available is different from a missing sample")
					return
				}
				require.EqualValues(t, 2200, got, "the original measurement already covered 800 MiB")
				SetGate(id, p, time.Now(), "normal", 3200)
				b := acquire(t, d, enabled())
				require.EqualValues(t, 200*mib, b.freeBytes)
				b.Close()
			})
		})
	}
}

func TestRollbackKeepsMeteredDebtInObserveOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, p := host(t), DefaultAdaptivePolicy()
		id := t.TempDir()
		d.info.ID, p.Mode = id, "hybrid"
		defer RemoveGate(id)
		sample := time.Now()
		SetGate(id, p, sample, "normal", 5000)
		a, err := BeginCreate(t.Context(), d, enabled())
		require.NoError(t, err)
		defer a.Close()
		require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
		require.NoError(t, a.ReserveDeployment())
		time.Sleep(time.Second)
		a.Commit()
		a.Close()

		// Rollback switches to Observe Only before checking RAM headroom
		// against the last healthy sample, taken before Docker committed.
		p.Mode = "observe"
		SetGate(id, p, time.Time{}, "unavailable", 0)
		require.Nil(t, currentGate(id))
		require.EqualValues(t, 5000, AvailableForGrowth(id, sample, 5000))
		require.EqualValues(t, 1000*mib, PendingMemory(id, sample))
		time.Sleep(time.Second)
		require.Zero(t, PendingMemory(id, time.Now()))
		require.EqualValues(t, 4000, AvailableForGrowth(id, time.Now(), 5000))
	})
}

func TestGlobalDeploymentClosesBeforeFirstEnforcingSample(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, p := host(t), DefaultAdaptivePolicy()
		id := t.TempDir()
		d.info.ID, p.Mode = id, "observe"
		defer RemoveGate(id)
		SetGate(id, p, time.Time{}, "unavailable", 0)
		up, err := BeginCreate(t.Context(), d, enabled())
		require.NoError(t, err)
		defer up.Close()
		require.NoError(t, up.Apply(&container.HostConfig{}, map[string]string{}, 1))
		require.NoError(t, up.ReserveDeployment())

		p.Mode = "hybrid"
		SetGate(id, p, time.Time{}, "unavailable", 0)
		up.Commit()
		up.Close()
		_, err = BeginCreate(t.Context(), d, enabled())
		require.ErrorContains(t, err, "unavailable")

		time.Sleep(31 * time.Second)
		at := time.Now()
		usable := AvailableForGrowth(id, at, 9000)
		require.EqualValues(t, 8000, usable)
		// The adaptive planner publishes the capped number. Never charge the
		// same growth again at publish or later admission.
		SetPlannedHostGate(id, p, at, "normal", 9000, usable, 0, nil, false, "")
		a := acquire(t, d, enabled())
		defer a.Close()
		require.EqualValues(t, 6000*mib, a.freeBytes)
		require.Zero(t, PendingMemory(id, at))
		time.Sleep(31 * time.Second)
		require.EqualValues(t, 8000, AvailableForGrowth(id, time.Now(), 8500))
		require.EqualValues(t, 7500, AvailableForGrowth(id, time.Now(), 7500))
	})
}

func TestRecoverySampleInFlightRetainsEarlierStartupCeiling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, p := host(t), DefaultAdaptivePolicy()
		id := t.TempDir()
		d.info.ID, p.Mode = id, "hybrid"
		defer RemoveGate(id)
		reserve := func() *Admission {
			a, err := BeginCreate(t.Context(), d, enabled())
			require.NoError(t, err)
			t.Cleanup(a.Close)
			require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
			require.NoError(t, a.ReserveDeployment())
			return a
		}
		SetGate(id, p, time.Now(), "normal", 5000)
		first := reserve()
		first.Commit()
		first.Close()
		time.Sleep(31 * time.Second)
		SetGate(id, p, time.Now(), "normal", 4900) // still capped at 4000
		second := reserve()
		SetGate(id, p, time.Time{}, "unavailable", 0)
		time.Sleep(31 * time.Second)
		reading := time.Now()
		time.Sleep(time.Second)
		second.Commit()
		second.Close()
		// The reading was captured before the second close, then published.
		// Deduct the newer 1000 once without losing the earlier startup cap.
		require.EqualValues(t, 1000*mib, PendingMemory(id, reading))
		require.EqualValues(t, 4000, AvailableForGrowth(id, reading, 4900))
		SetGate(id, p, reading, "normal", 4900)
		a := acquire(t, d, enabled())
		defer a.Close()
		require.EqualValues(t, 1000*mib, a.freeBytes)
		time.Sleep(31 * time.Second)
		require.EqualValues(t, 3000, AvailableForGrowth(id, time.Now(), 4900))
	})
}
