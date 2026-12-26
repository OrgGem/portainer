package adaptive

import (
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestRecreateProtectsAdoptedBaselineFromConcurrentRecovery(t *testing.T) {
	c, e, ep, p := fixture(t)
	p.CPUWeights, p.MemoryReservation = false, false
	p.Rules = []runtimepolicy.Rule{
		{Scope: "container", Target: "job-0", Priority: "normal", MaxCPUPercent: 5, Adopt: true},
		{Scope: "container", Target: "job-1", Priority: "normal", Adopt: true},
	}
	adoptedWorkers(e, 2, nanoPerCPU/5)
	old := e.resources["job-0"]
	old.NanoCPUs = nanoPerCPU / 2
	e.resources["job-0"] = old
	h := activate(t, c, e, ep, p)
	for id, baseCPU := range map[string]int64{"job-0": 3 * nanoPerCPU, "job-1": 2 * nanoPerCPU / 5} {
		current := LimitsFrom(&container.HostConfig{Resources: e.resources[id]})
		original := current
		original.NanoCPUs = baseCPU
		h.Changes[id] = checkpoint{Name: id, Original: original, Applied: current, At: time.Now().Add(-time.Hour)}
	}
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, 1)
	// job-0 is currently throttled to 0.5 but can roll back to 3. The
	// remaining 0.2 CPU already belongs to job-1, which is due to recover.
	up, err := runtimepolicy.BeginReplacement(t.Context(), e, portainer.DefaultRuntimeResourcePolicy())
	require.NoError(t, err)
	defer up.Close()
	cfg := &container.HostConfig{Resources: old}
	up.ReplaceContainer("job-0", cfg)
	labels := map[string]string{}
	require.NoError(t, up.ApplyTo(cfg, labels, 1, "job-0", "", ""))
	require.NoError(t, up.ReserveDeployment())
	check := func() {
		t.Helper()
		measure(t, c, e, h, p.Samples)
		require.Equal(t, "normal", h.sample.Pressure)
		require.EqualValues(t, nanoPerCPU/5, e.resources["job-1"].NanoCPUs)
		require.Empty(t, e.writes)
	}
	check() // The original still runs and must count exactly once.
	e.items[0].State = "exited"
	e.items[0].Names = []string{"/job-0-old"}
	check() // Its full allocation is now held by the deployment.
	up.CommitReplacement("new")
	e.items = append(e.items, container.Summary{ID: "new", Names: []string{"/job-0"}, State: "running", Labels: labels})
	e.resources["new"] = cfg.Resources
	check() // The new label and residual rollback reserve together hold 3.
	e.items = e.items[1:]
	up.CompleteReplacement()
	up.Close()
	measure(t, c, e, h, p.Samples)
	require.Greater(t, e.resources["job-1"].NanoCPUs, int64(nanoPerCPU/5))
}
