package runtimepolicy

import (
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func TestFirstManualCPUOnUnlimitedAdoption(t *testing.T) {
	for _, mode := range []string{"static", "hybrid", "observe"} {
		t.Run(mode, func(t *testing.T) {
			d, p := enforcing(t)
			p.Mode = mode
			cur := container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "web", HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 256 * mib}}}, Config: &container.Config{}}
			adopted := map[string]Adopted{"web": {CPU: 0, MaxCPU: nano, Memory: 256 * mib}}
			SetHostGate(d.info.ID, p, time.Now(), "normal", 5000, adopted, true)
			for _, v := range []container.Resources{{NanoCPUs: nano / 2}, {CPUQuota: 50000}} {
				limited, err := CheckHostUpdate(d.info.ID, cur, &v)
				require.NoError(t, err)
				require.Equal(t, mode != "observe", limited)
			}
			if mode == "observe" {
				return
			}
			for _, v := range []container.Resources{{NanoCPUs: 2 * nano}, {CPUQuota: 150000}} {
				_, err := CheckHostUpdate(d.info.ID, cur, &v)
				require.Error(t, err)
			}
			adopted["web"] = Adopted{Memory: 256 * mib}
			SetHostGate(d.info.ID, p, time.Now(), "normal", 5000, adopted, true)
			_, err := CheckHostUpdate(d.info.ID, cur, &container.Resources{NanoCPUs: nano / 2})
			require.ErrorContains(t, err, "explicit maximum CPU")
		})
	}
}

func TestReplacementCPURespectsCeilingsAndPressure(t *testing.T) {
	d, p := enforcing(t)
	v := servingReplica("app", 512)
	d.items = []container.Summary{v}
	for _, tc := range []struct {
		pressure string
		over     bool
	}{{"normal", false}, {"normal", true}, {"high", false}} {
		SetHostGate(d.info.ID, p, time.Now(), tc.pressure, 5000, nil, tc.over)
		a := replace(t, d, enabled())
		a.ReplaceContainer(v.ID)
		for _, cfg := range []container.Resources{{NanoCPUs: nano / 4}, {CPUQuota: 25000, CPUPeriod: 100000}} {
			h := container.HostConfig{Resources: cfg}
			err := a.RestoreCPUForReplacement(&h, v.Labels, nano)
			if tc.over || tc.pressure != "normal" {
				require.Error(t, err)
				require.Equal(t, cfg, h.Resources)
				continue
			}
			require.NoError(t, err)
			if cfg.CPUQuota > 0 {
				require.EqualValues(t, 80000, h.CPUQuota)
			} else {
				require.EqualValues(t, 800000000, h.NanoCPUs)
			}
		}
		a.Close()
	}
}
