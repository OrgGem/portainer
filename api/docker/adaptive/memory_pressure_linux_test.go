//go:build linux

package adaptive

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/memorypriority"
	"github.com/stretchr/testify/require"
)

// Scope reads to this pair. The isolatedEngine embedded here still allows
// mutations only on the worker, even if a bug were to select the pressure source.
type memoryPressurePair struct {
	isolatedEngine
	exception string
}

func (e memoryPressurePair) ContainerList(ctx context.Context, opts container.ListOptions) ([]container.Summary, error) {
	items, err := e.Client.ContainerList(ctx, opts)
	return slices.DeleteFunc(items, func(s container.Summary) bool { return s.ID != e.id && s.ID != e.exception }), err
}

// Only the budget is simulated. Read actual cgroup usage on every decision,
// including both verification reads before SIGTERM. Do not charge host memory
// or unrelated workloads to this Docker budget.
func (e memoryPressurePair) available(ctx context.Context, ceiling int64) (int64, error) {
	items, err := e.ContainerList(ctx, container.ListOptions{})
	if err != nil {
		return 0, err
	}
	found := false
	remaining := ceiling
	for _, item := range items {
		stats, err := e.ContainerStatsOneShot(ctx, item.ID)
		if err != nil {
			return 0, err
		}
		var counters container.StatsResponse
		err = json.NewDecoder(stats.Body).Decode(&counters)
		stats.Body.Close()
		if err != nil {
			return 0, err
		}
		usage := counters.MemoryStats.Usage
		// Docker 28 and older leave the ID out of a one-shot reading.
		if (counters.ID != "" && counters.ID != item.ID) || usage == 0 || usage > 96<<20 {
			return 0, fmt.Errorf("invalid test memory counters for %s", item.ID)
		}
		if item.ID == e.exception {
			found = true
		}
		remaining -= int64(usage)
	}
	if !found {
		return 0, fmt.Errorf("protected pressure service stopped")
	}
	return max(0, remaining), nil
}

func TestHybridDockerProtectedPressure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	worker, info := startIsolatedWorkload(t, ctx, 100000000, 64<<20, "sh", "-c", "trap 'exit 0' TERM; while :; do sleep 1; done")
	t.Cleanup(func() { runtimepolicy.SetQuarantines(info.ID, nil) })
	cfg := &container.Config{
		Image: os.Getenv("PORTAINER_TEST_HYBRID_IMAGE"), Cmd: []string{"sleep", "480"}, User: "65534:65534",
		Labels: map[string]string{"io.portainer.memory.protected": "true", "com.docker.compose.project": "portainer-cgroup-test", "com.docker.compose.service": "exception"},
	}
	hc := &container.HostConfig{NetworkMode: "none", ReadonlyRootfs: true, ShmSize: 64 << 20, Resources: container.Resources{NanoCPUs: 100000000, Memory: 96 << 20}}
	tmp, err := worker.Client.ContainerCreate(ctx, cfg, hc, nil, nil, "")
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		require.NoError(t, worker.Client.ContainerRemove(cleanup, tmp.ID, container.RemoveOptions{Force: true}))
	})
	require.NoError(t, worker.Client.ContainerStart(ctx, tmp.ID, container.StartOptions{}))
	cli := memoryPressurePair{isolatedEngine: worker, exception: tmp.ID}
	before, err := cli.ContainerInspect(ctx, cli.exception)
	require.NoError(t, err)
	require.True(t, before.State.Running)
	// 256 MiB assumed total, 224 MiB standard reserve. The temporary
	// 48 MiB file in a bounded tmpfs crosses the threshold without host stress.
	const ceiling = 256 << 20
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "observe"
	p.MinAvailableMiB = 128
	m := memorypriority.Policy{Mode: "observe", RecoveryStableSeconds: 30,
		ThresholdsMiB: memorypriority.Thresholds{Standard: 224, Priority: 160, LastResort: 128, RecoverAbove: 240},
		KeepOrder: []memorypriority.Rule{
			memoryRule(strings.TrimPrefix(before.Name, "/"), "locked"),
			{Target: memorypriority.Target{Scope: "stack", Value: "portainer-cgroup-test"}, Tier: "standard", MinRunning: 0},
		}}
	p.MemoryProtection = &m
	c, e, ep, _ := fixture(t)
	e.info = info
	c.open = func(*portainer.Endpoint) (engine, error) { return cli, nil }
	c.memory = func(ctx context.Context, _ *portainer.Endpoint) (resourcemetrics.MemorySnapshot, error) {
		remaining, err := cli.available(ctx, ceiling)
		return resourcemetrics.MemorySnapshot{Total: info.MemTotal, Available: remaining}, err
	}
	// Adapt the measured free budget to the common host reader for this test
	// only. The production sampler and Docker host configuration stay unchanged.
	c.read = func(ctx context.Context, ep *portainer.Endpoint, _ system.Info) (resourcemetrics.Usage, error) {
		mem, err := c.memory(ctx, ep)
		if err != nil {
			return resourcemetrics.Usage{}, err
		}
		t.Logf("Docker test ceiling 256 MiB, measured usage %.2f MiB, remaining %.2f MiB", float64(ceiling-mem.Available)/(1<<20), float64(mem.Available)/(1<<20))
		return resourcemetrics.Usage{SampledAt: time.Now().UTC(), CPU: resourcemetrics.Metric{Total: resourcemetrics.Number(float64(info.NCPU)), Used: resourcemetrics.Number(.1)}, Memory: resourcemetrics.Metric{Total: resourcemetrics.Number(float64(info.MemTotal)), Used: resourcemetrics.Number(float64(info.MemTotal - mem.Available))}}, nil
	}
	_, err = c.Request(ctx, ep, &Change{Policy: p}, false)
	require.NoError(t, err)
	obj, _ := c.hosts.Load(info.ID)
	h := obj.(*host)
	c.tick(ctx, info.ID, h)
	require.Greater(t, h.sample.AvailableMiB, m.ThresholdsMiB.Standard, h.message)
	require.Len(t, h.protection.Inventory, 2)
	require.Empty(t, h.protection.NextID)
	out, err := exec.CommandContext(ctx, "docker", "exec", cli.exception, "dd", "if=/dev/zero", "of=/dev/shm/pressure", "bs=1M", "count=48").CombinedOutput()
	require.NoError(t, err, string(out))
	c.tick(ctx, info.ID, h)
	require.Equal(t, cli.id, h.protection.NextID, h.message)
	require.LessOrEqual(t, h.sample.AvailableMiB, int64(208))
	require.Empty(t, h.MemoryState.Quarantined)
	actual, err := cli.ContainerInspect(ctx, cli.id)
	require.NoError(t, err)
	require.True(t, actual.State.Running)
	require.True(t, actual.HostConfig.RestartPolicy.IsAlways())
	m.Mode = "enforce"
	p.Mode = "hybrid"
	_, err = c.Request(ctx, ep, &Change{Revision: h.Revision, Policy: p, MemoryInventoryToken: h.protection.InventoryToken}, false)
	require.NoError(t, err)
	c.tick(ctx, info.ID, h)
	require.True(t, runtimepolicy.IsQuarantined(info.ID, cli.id), h.message)
	require.Eventually(t, func() bool {
		v, err := cli.ContainerInspect(ctx, cli.id)
		return err == nil && stoppedForMemory(v, cli.id)
	}, 20*time.Second, 250*time.Millisecond)
	c.tick(ctx, info.ID, h)
	require.Equal(t, "stopped", h.MemoryState.Quarantined[cli.id].Phase)
	require.Len(t, h.MemoryState.Quarantined, 1)
	require.False(t, runtimepolicy.IsQuarantined(info.ID, cli.exception))
	out, err = exec.CommandContext(ctx, "docker", "exec", cli.exception, "rm", "/dev/shm/pressure").CombinedOutput()
	require.NoError(t, err, string(out))
	c.tick(ctx, info.ID, h)
	require.Greater(t, h.sample.AvailableMiB, m.ThresholdsMiB.RecoverAbove, h.message)
	after, err := cli.ContainerInspect(ctx, cli.exception)
	require.NoError(t, err)
	require.True(t, after.State.Running)
	require.Equal(t, before.State.StartedAt, after.State.StartedAt)
	require.Equal(t, before.RestartCount, after.RestartCount)
	require.Equal(t, before.HostConfig.RestartPolicy, after.HostConfig.RestartPolicy)
	require.True(t, runtimepolicy.IsQuarantined(info.ID, cli.id))
	t.Log("PASS exception stayed running, no restart. Worker quarantined only in Hybrid, RAM released without automatic restart.")
}
