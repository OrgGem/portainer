//go:build linux

package adaptive

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

// The real Engine is restricted to a single disposable container. Simulate
// pressure at the metrics boundary instead of putting load on the runner.
type isolatedEngine struct {
	*client.Client
	id string
}

func (e isolatedEngine) Close() error { return nil }

func (e isolatedEngine) ContainerList(ctx context.Context, opts container.ListOptions) ([]container.Summary, error) {
	opts.Filters = filters.NewArgs(filters.Arg("id", e.id))
	return e.Client.ContainerList(ctx, opts)
}

func (e isolatedEngine) ContainerUpdate(ctx context.Context, id string, update container.UpdateConfig) (container.UpdateResponse, error) {
	if id != e.id {
		return container.UpdateResponse{}, fmt.Errorf("unexpected workload in isolated resource test")
	}
	return e.Client.ContainerUpdate(ctx, id, update)
}

func TestHybridDockerCgroup(t *testing.T) {
	image := os.Getenv("PORTAINER_TEST_HYBRID_IMAGE")
	if image == "" {
		t.Skip("set PORTAINER_TEST_HYBRID_IMAGE to a local Alpine image on an isolated Docker host")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	require.NoError(t, err)
	defer cli.Close()
	info, err := cli.Info(ctx)
	require.NoError(t, err)
	if reason := unsupported(info); reason != "" {
		if os.Getenv("CI") == "true" {
			t.Fatal(reason)
		}
		t.Skip(reason)
	}
	const initial = 100_000_000
	// Docker keeps the requested bytes. Linux enforces a page-aligned limit.
	const ram = (64 << 20) + 2862
	cfg := &container.Config{
		Image: image, Cmd: []string{"sleep", "360"}, User: "65534:65534",
		Labels: map[string]string{
			runtimepolicy.Label:              fmt.Sprintf("%d:%d:0", initial, ram),
			"com.docker.compose.project":     "portainer-cgroup-test",
			"com.docker.compose.service":     "worker",
			"com.docker.compose.config-hash": "fixture",
		},
	}
	host := &container.HostConfig{
		NetworkMode: "none", ReadonlyRootfs: true,
		Resources: container.Resources{NanoCPUs: initial, Memory: ram},
	}
	tmp, err := cli.ContainerCreate(ctx, cfg, host, nil, nil, "")
	require.NoError(t, err)
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		require.NoError(t, cli.ContainerRemove(cleanup, tmp.ID, container.RemoveOptions{Force: true}))
	}()
	require.NoError(t, cli.ContainerStart(ctx, tmp.ID, container.StartOptions{}))
	inspect := func() container.InspectResponse {
		item, err := cli.ContainerInspect(ctx, tmp.ID)
		require.NoError(t, err)
		require.True(t, item.State.Running)
		require.EqualValues(t, ram, item.HostConfig.Memory)
		return item
	}
	before := inspect()
	stats, err := cli.ContainerStatsOneShot(ctx, tmp.ID)
	require.NoError(t, err)
	var counters container.StatsResponse
	err = json.NewDecoder(stats.Body).Decode(&counters)
	stats.Body.Close()
	require.NoError(t, err)
	actual := counters.MemoryStats.Limit
	require.True(t, runtimepolicy.MatchesMemoryLimit(ram, actual, 0), "configured=%d stats=%d", ram, actual)
	t.Logf("Docker configured %d bytes, stats reported %d", ram, actual)
	check := func(want int64) {
		t.Helper()
		item := inspect()
		require.Equal(t, before.State.StartedAt, item.State.StartedAt)
		require.Equal(t, before.RestartCount, item.RestartCount)
		require.Equal(t, want, item.HostConfig.NanoCPUs)
		t.Logf("Observed %d nanoCPUs, unchanged start time and restart count", want)
		if info.CgroupVersion == "2" {
			// Read the kernel control, not only the daemon's saved config.
			out, err := exec.CommandContext(ctx, "docker", "exec", tmp.ID, "cat", "/sys/fs/cgroup/cpu.max", "/sys/fs/cgroup/memory.max").CombinedOutput()
			require.NoError(t, err, string(out))
			require.Equal(t, fmt.Sprintf("%d 100000\n%d", want/10000, actual), strings.TrimSpace(string(out)))
		}
	}
	c, e, ep, p := fixture(t)
	e.info = info
	defer runtimepolicy.RemoveGate(info.ID)
	c.open = func(*portainer.Endpoint) (engine, error) { return isolatedEngine{cli, tmp.ID}, nil }
	e.usage.CPU.Total = resourcemetrics.Number(float64(info.NCPU))
	e.usage.CPU.Used = e.usage.CPU.Total
	e.usage.Memory.Total = resourcemetrics.Number(float64(info.MemTotal))
	e.usage.Memory.Used = resourcemetrics.Number(float64(info.MemTotal) / 4)
	p.Rules = []runtimepolicy.Rule{{Scope: "container", Target: strings.TrimPrefix(before.Name, "/"), Priority: "background"}}
	p.CPUWeights = false
	p.MemoryReservation = false
	h := activate(t, c, e, ep, p)
	check(initial)
	measure(t, c, e, h, p.Samples)
	check(90_000_000)
	// Model an overcommitted host after an actual cgroup reduction. A
	// Compose redeploy must not undo it, even with the original label.
	runtimepolicy.SetHostGate(info.ID, h.Policy, time.Now(), "normal", info.MemTotal*3/4>>20, nil, true)
	admit := func(cpu int64) error {
		a, err := runtimepolicy.BeginReplacement(ctx, isolatedEngine{cli, tmp.ID}, portainer.DefaultRuntimeResourcePolicy())
		require.NoError(t, err)
		require.NotNil(t, a)
		defer a.Close()
		a.ReplaceService("portainer-cgroup-test", "worker")
		next := &container.HostConfig{Resources: container.Resources{NanoCPUs: cpu, Memory: ram}}
		return a.ApplyTo(next, map[string]string{}, 1, "", "portainer-cgroup-test", "worker")
	}
	require.ErrorContains(t, admit(initial), "must not increase")
	require.NoError(t, admit(90_000_000))
	t.Log("Compose admission rejected growth and accepted the live CPU ceiling while over budget")
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	measure(t, c, e, h, 1)
	s, err := c.Request(ctx, ep, &Change{Revision: h.Revision}, true)
	require.NoError(t, err)
	require.False(t, s.CanRollback)
	require.Equal(t, "observe", s.Policy.Mode)
	check(initial)
}
