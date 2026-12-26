package runtimepolicy

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func TestReplacementPairsCreditWithCurrentHostMemory(t *testing.T) {
	for _, kind := range []string{"recreate", "compose"} {
		for _, tc := range []struct {
			name      string
			available int64
			message   string
		}{
			{"sufficient", 2750, ""},
			{"service-grew", 2050, "minimum available"},
			{"no-reader", 0, "minimum available"},
			{"agent-offline", 0, "cannot confirm free host memory"},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				d, p := enforcing(t)
				d.items = []container.Summary{servingReplica("old", 1000)}
				live := &measuredEngine{engine: d, hard: map[string]int64{"old": 1000 * mib}, anon: map[string]int64{"old": 100 * mib}, statsKey: "anon"}
				// The old process grows 700 MiB after the dashboard sample.
				// Reusing the old 2750 MiB with the new 800 MiB credit would
				// leave just 1850 MiB at peak, below the 2000 MiB reserve.
				reads := 0
				var meta GateContext
				if tc.name != "no-reader" {
					meta.ReadMemory = func(context.Context) (int64, error) {
						reads++
						if tc.name == "agent-offline" {
							return 0, errors.New("offline")
						}
						return tc.available * mib, nil
					}
				}
				SetPlannedHostGate(d.info.ID, p, time.Now().Add(-20*time.Second), "normal", 2750, 2750, 4096, nil, false, "", meta)
				live.anon["old"] = 800 * mib
				up, err := BeginReplacement(t.Context(), live, enabled())
				require.NoError(t, err)
				defer up.Close()
				if kind == "compose" {
					up.ReplaceService("lab", "api")
				} else {
					up.ReplaceContainer("old")
				}
				err = up.ApplyTo(&container.HostConfig{Resources: container.Resources{Memory: 1000 * mib}}, map[string]string{}, 1, "old", "lab", "api")
				if tc.message == "" {
					require.NoError(t, err)
					require.EqualValues(t, 200*mib, up.requested)
				} else {
					require.ErrorContains(t, err, tc.message)
				}
				if meta.ReadMemory != nil {
					require.Equal(t, 1, reads)
				}
			})
		}
	}
}

func TestReplacementRechecksGateAfterJournalWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, p := host(t), DefaultAdaptivePolicy()
		d.info.ID, p.Mode = t.TempDir(), "hybrid"
		t.Cleanup(func() { RemoveGate(d.info.ID) })
		// A successful write does not make an expired host sample usable.
		meta := GateContext{Revision: 3, Record: func(r Recovery) error {
			require.Equal(t, "old", r.OriginalID)
			time.Sleep(time.Duration(2*p.IntervalSeconds+16) * time.Second)
			return nil
		}}
		SetPlannedHostGate(d.info.ID, p, time.Now(), "normal", 8000, 8000, 4096, nil, false, "", meta)
		a := replace(t, d, enabled())
		a.ReplaceContainer("old")
		require.NoError(t, a.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "old", "", ""))
		require.NoError(t, a.ReserveDeployment())
		require.ErrorContains(t, a.VerifyReplacement(), "stale host resource measurements")
	})
}
