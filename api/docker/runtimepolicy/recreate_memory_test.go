package runtimepolicy

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

// Host memory is 10,000 MiB, with 2,000 reserved. The old container is
// using 100 of its 1,000 MiB. Restarting it can consume another 900 MiB.
func planRecreateMemory(t *testing.T, mode string, target, available int64) (*measuredEngine, AdaptivePolicy, *Admission) {
	t.Helper()
	d, p := host(t), DefaultAdaptivePolicy()
	d.info.ID = t.TempDir()
	t.Cleanup(func() { RemoveGate(d.info.ID) })
	p.Mode = mode
	p.Rules = []Rule{{Scope: "container", Target: "old", Priority: "normal", MaxMemoryPercent: int(target / 100)}}
	d.items = []container.Summary{servingReplica("old", 1000)}
	live := &measuredEngine{engine: d, hard: map[string]int64{"old": 1000 * mib}, anon: map[string]int64{"old": 100 * mib}, statsKey: "anon"}
	SetGate(d.info.ID, p, time.Now(), "normal", available)
	up, err := BeginReplacement(t.Context(), live, enabled())
	require.NoError(t, err)
	t.Cleanup(up.Close)
	cfg := &container.HostConfig{Resources: container.Resources{NanoCPUs: 800000000, Memory: 1000 * mib, MemorySwap: 1000 * mib}}
	up.ReplaceContainer("old", cfg)
	up.ReserveRollbackMemory(true, cfg)
	require.NoError(t, up.ApplyTo(cfg, servingReplica("old", 1000).Labels, 1, "old", "lab", "api"))
	require.Equal(t, target*mib, cfg.Memory)
	return live, p, up
}

func TestRecreateMemoryHandoff(t *testing.T) {
	for _, mode := range []string{"hybrid", "static"} {
		for _, target := range []int64{1000, 200} {
			for _, gap := range []string{"none", "unavailable", "sampled"} {
				for _, outcome := range []string{"creation-failed", "start-failed", "success"} {
					t.Run(fmt.Sprintf("%s/%d/%s/%s", mode, target, gap, outcome), func(t *testing.T) {
						synctest.Test(t, func(t *testing.T) {
							checkRecreateMemory(t, mode, target, gap, outcome)
						})
					})
				}
			}
		}
	}
}

func checkRecreateMemory(t *testing.T, mode string, target int64, gap, outcome string) {
	t.Helper()
	d, p, up := planRecreateMemory(t, mode, target, 3000)
	id := d.info.ID
	check := func(spare int64) {
		t.Helper()
		nextPolicy := enabled()
		nextPolicy.MemoryPercent = 20 // Allow a 1,001 MiB request without per-container clamping.
		next, err := BeginCreate(t.Context(), d, nextPolicy)
		require.NoError(t, err)
		defer next.Close()
		require.Equal(t, spare*mib, next.freeBytes)
		cfg := &container.HostConfig{Resources: container.Resources{Memory: (spare + 1) * mib}}
		require.ErrorContains(t, next.Apply(cfg, map[string]string{}, 1), "minimum available")
		cfg.Memory = spare * mib
		require.NoError(t, next.Apply(cfg, map[string]string{}, 1))
	}
	require.NoError(t, up.ReserveDeployment())
	require.EqualValues(t, 900*mib, PendingMemory(id, time.Now()))
	d.items[0].State = "exited"
	check(100)
	time.Sleep(time.Second)
	switch gap {
	case "unavailable":
		SetGate(id, p, time.Time{}, "unavailable", 0)
	case "sampled":
		SetGate(id, p, time.Now(), "normal", 3100)
		require.EqualValues(t, 1000*mib, PendingMemory(id, time.Now()))
		check(100)
	}

	time.Sleep(time.Second)
	if outcome != "creation-failed" {
		up.CommitReplacement("new")
	}
	spare := int64(100)
	if outcome == "success" {
		up.CompleteReplacement()
		d.items = []container.Summary{servingReplica("new", target)}
		spare = 1100 - target
	} else {
		d.items[0].State = "running"
	}
	up.Close()
	up.Close()
	if gap == "unavailable" {
		_, err := BeginCreate(t.Context(), d, enabled())
		require.ErrorContains(t, err, "unavailable")
	} else {
		check(spare)
	}
	time.Sleep(31 * time.Second)
	SetGate(id, p, time.Now(), "normal", 3000)
	check(spare)
	time.Sleep(90 * time.Second)
	SetGate(id, p, time.Now(), "normal", 3000)
	check(1000)
}

func TestRecreateRequiresRollbackMemoryBeforeStop(t *testing.T) {
	d, _, up := planRecreateMemory(t, "hybrid", 200, 2800)
	// There is room for the target, but not the running predecessor.
	require.ErrorContains(t, up.ReserveDeployment(), "restart the previous container")
	up.Close()
	require.Zero(t, PendingMemory(d.info.ID, time.Now()))
}

func TestRecreateUncertainOutcomeProtectsBothIDs(t *testing.T) {
	d, _, up := planRecreateMemory(t, "hybrid", 200, 4000)
	at := up.gate.sampleAt
	require.NoError(t, up.ReserveDeployment())
	up.CommitReplacement("new")
	up.MarkRecoveryPending("new", "unconfirmed stop")
	up.Close()
	require.EqualValues(t, 1100*mib, PendingMemory(d.info.ID, at))
}

func TestFailedPlanDoesNotPinStartupCeiling(t *testing.T) {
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

		time.Sleep(31 * time.Second)
		require.EqualValues(t, 8000, AvailableForGrowth(id, time.Now(), 9000))
		// Reconciliation failed and the reading was never published.
		SetGate(id, p, time.Time{}, "unavailable", 0)
		time.Sleep(31 * time.Second)
		at := time.Now()
		require.EqualValues(t, 6000, AvailableForGrowth(id, at, 7000))
		SetPlannedHostGate(id, p, at, "normal", 7000, 5900, 0, nil, false, "")
		require.EqualValues(t, 5900, currentGate(id).usableMiB())
		time.Sleep(31 * time.Second)
		require.EqualValues(t, 6000, AvailableForGrowth(id, time.Now(), 9000))
	})
}

func TestReplacementRefreshCapsCompetingAdmissions(t *testing.T) {
	for _, accepted := range []bool{true, false} {
		t.Run(fmt.Sprintf("accepted=%t", accepted), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, p := host(t), DefaultAdaptivePolicy()
				id := t.TempDir()
				d.info.ID, p.Mode = id, "hybrid"
				defer RemoveGate(id)
				d.items = []container.Summary{servingReplica("old", 1000)}
				live := &measuredEngine{engine: d, hard: map[string]int64{"old": 1000 * mib}, anon: map[string]int64{"old": 800 * mib}, statsKey: "anon"}
				initial := time.Now()
				available := int64(2500)
				if !accepted {
					available = 2100
				}
				reader := GateContext{ReadMemory: func(context.Context) (int64, error) { return available * mib, nil }}
				SetPlannedHostGate(id, p, initial, "normal", 3000, 3000, 0, nil, false, "", reader)
				time.Sleep(19 * time.Second)
				late := time.Now()
				time.Sleep(time.Second)
				up, err := BeginReplacement(t.Context(), live, enabled())
				require.NoError(t, err)
				defer up.Close()
				up.ReplaceContainer("old")
				err = up.ApplyTo(&container.HostConfig{}, servingReplica("old", 1000).Labels, 1, "old", "lab", "api")
				check := func(spare int64) {
					t.Helper()
					b := acquire(t, d, enabled())
					defer b.Close()
					require.Equal(t, spare*mib, b.freeBytes)
				}
				if !accepted {
					require.ErrorContains(t, err, "minimum available")
					up.Close()
					check(100)
					require.EqualValues(t, 2100, AvailableForGrowth(id, late, 3000))
					SetGate(id, p, late, "normal", 3000)
					check(100)
					time.Sleep(31 * time.Second)
					SetGate(id, p, time.Now(), "normal", 3000)
					check(1000)
					return
				}
				require.NoError(t, err)
				require.NoError(t, up.ReserveDeployment())
				check(300)
				up.CommitReplacement("new")
				d.items = []container.Summary{servingReplica("new", 1000)}
				up.CompleteReplacement()
				up.Close()
				check(300)
				require.Equal(t, initial, currentGate(id).sampleAt)
				time.Sleep(31 * time.Second)
				SetGate(id, p, time.Now(), "normal", 3000)
				check(300)
			})
		})
	}
}

func TestRecreateFirstEnforcedLimitHoldsFinitePredecessor(t *testing.T) {
	for _, tc := range []struct {
		name              string
		mode              string
		running           bool
		memory, available int64
		allowed           bool
		wantHold          int64
	}{
		{"running", "hybrid", true, 1000, 3000, true, 1000},
		{"rollback-does-not-fit", "static", true, 1000, 2800, false, 0},
		{"stopped", "hybrid", false, 1000, 2800, true, 200},
		{"unlimited", "hybrid", true, 0, 2800, true, 200},
		{"observe", "observe", true, 1000, 2800, true, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, p := host(t), DefaultAdaptivePolicy()
			id := d.info.ID
			defer RemoveGate(id)
			p.Mode = tc.mode
			at := time.Now()
			SetGate(id, p, at, "normal", tc.available)
			// Docker's label filter omits this unmanaged container.
			global := enabled()
			global.MemoryPercent = 2
			up := replace(t, d, global)
			defer up.Close()
			cfg := &container.HostConfig{Resources: container.Resources{Memory: tc.memory * mib}}
			up.ReplaceContainer("legacy", cfg)
			up.ReserveRollbackMemory(tc.running, cfg)
			require.NoError(t, up.ApplyTo(cfg, map[string]string{}, 1, "legacy", "", ""))
			require.EqualValues(t, 200*mib, cfg.Memory)
			err := up.ReserveDeployment()
			if !tc.allowed {
				require.ErrorContains(t, err, "restart the previous container")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantHold*mib, PendingMemory(id, at))
			up.Close()
			if tc.running && tc.memory > 0 && tc.mode != "observe" {
				require.Equal(t, tc.memory*mib, PendingMemory(id, at))
			}
		})
	}
}
