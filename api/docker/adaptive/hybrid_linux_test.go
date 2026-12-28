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
	"github.com/docker/docker/api/types/system"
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

func (e isolatedEngine) ContainerKill(ctx context.Context, id, signal string) error {
	if e.id != id || signal != "SIGTERM" {
		return fmt.Errorf("signal outside isolated test")
	}
	return e.Client.ContainerKill(ctx, id, signal)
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

func startIsolatedWorkload(t *testing.T, ctx context.Context, cpu, ram int64, command ...string) (isolatedEngine, system.Info) {
	t.Helper()
	image := os.Getenv("PORTAINER_TEST_HYBRID_IMAGE")
	if image == "" {
		t.Skip("set PORTAINER_TEST_HYBRID_IMAGE to a local Alpine image on an isolated Docker host")
	}
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	require.NoError(t, err)
	t.Cleanup(func() { cli.Close() })
	info, err := cli.Info(ctx)
	require.NoError(t, err)
	if reason := unsupported(info); reason != "" {
		if os.Getenv("CI") == "true" {
			t.Fatal(reason)
		}
		t.Skip(reason)
	}
	cfg := &container.Config{
		Image: image, Cmd: []string{"sleep", "360"}, User: "65534:65534",
		Labels: map[string]string{
			runtimepolicy.Label:              fmt.Sprintf("%d:%d:0", cpu, ram),
			"com.docker.compose.project":     "portainer-cgroup-test",
			"com.docker.compose.service":     "worker",
			"com.docker.compose.config-hash": "fixture",
		},
	}
	host := &container.HostConfig{
		NetworkMode: "none", ReadonlyRootfs: true,
		Resources: container.Resources{NanoCPUs: cpu, Memory: ram},
	}
	if len(command) > 0 {
		cfg.Cmd = command
		host.RestartPolicy = container.RestartPolicy{Name: container.RestartPolicyAlways}
	}
	tmp, err := cli.ContainerCreate(ctx, cfg, host, nil, nil, "")
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		require.NoError(t, cli.ContainerRemove(cleanup, tmp.ID, container.RemoveOptions{Force: true}))
	})
	require.NoError(t, cli.ContainerStart(ctx, tmp.ID, container.StartOptions{}))
	t.Cleanup(func() { runtimepolicy.RemoveGate(info.ID) })
	return isolatedEngine{cli, tmp.ID}, info
}

func TestHybridDockerCgroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	const initial = 100_000_000
	// Docker keeps the requested bytes. Linux enforces a page-aligned limit.
	const ram = (64 << 20) + 2862
	cli, info := startIsolatedWorkload(t, ctx, initial, ram)
	inspect := func() container.InspectResponse {
		item, err := cli.ContainerInspect(ctx, cli.id)
		require.NoError(t, err)
		require.True(t, item.State.Running)
		require.EqualValues(t, ram, item.HostConfig.Memory)
		return item
	}
	before := inspect()
	stats, err := cli.ContainerStatsOneShot(ctx, cli.id)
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
			out, err := exec.CommandContext(ctx, "docker", "exec", cli.id, "cat", "/sys/fs/cgroup/cpu.max", "/sys/fs/cgroup/memory.max").CombinedOutput()
			require.NoError(t, err, string(out))
			require.Equal(t, fmt.Sprintf("%d 100000\n%d", want/10000, actual), strings.TrimSpace(string(out)))
		}
	}
	c, e, ep, p := fixture(t)
	e.info = info
	c.open = func(*portainer.Endpoint) (engine, error) { return cli, nil }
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
		a, err := runtimepolicy.BeginReplacement(ctx, cli, portainer.DefaultRuntimeResourcePolicy())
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

	// Exercise deployment slots and managed builder accounting against the
	// real daemon without replacing or throttling the running workload.
	p.Mode = "static"
	p.Overrides = runtimepolicy.Overrides{MaxConcurrentDeployments: 1, BuildCPUPercent: 10, BuildMemoryPercent: 10}
	runtimepolicy.SetGate(info.ID, p, time.Now(), "normal", info.MemTotal*3/4>>20)
	policy := portainer.DeploymentPolicy{Enabled: true, MaxConcurrentDeployments: 2}
	first, done := runtimepolicy.WithComposeDeployment(ctx, policy)
	defer done()
	next, finish := runtimepolicy.WithComposeDeployment(ctx, policy)
	defer finish()
	require.NoError(t, runtimepolicy.AdmitComposePhase(first, cli))
	require.ErrorContains(t, runtimepolicy.AdmitComposePhase(next, cli), "concurrent deployments")
	plan, err := runtimepolicy.DaemonBuildPlan(info.ID, portainer.DefaultComposeBuildPolicy(), func() (portainer.RuntimeResourcePolicy, error) { return portainer.DefaultRuntimeResourcePolicy(), nil })
	require.NoError(t, err)
	require.Equal(t, 10, plan.Build.CPUPercent)
	require.Equal(t, 10, plan.Build.MemoryPercent)
	quota := int64(info.NCPU) * 100000000
	budget := info.MemTotal / 100 * 10
	release, err := runtimepolicy.ReserveBuild(ctx, cli, info, plan.Runtime, quota, budget)
	require.NoError(t, err)
	defer release()
	cpu, mem := runtimepolicy.ActiveBuildBudget(info.ID)
	require.Equal(t, quota, cpu)
	require.Equal(t, budget, mem)
	release()
	done()
	require.NoError(t, runtimepolicy.AdmitComposePhase(next, cli))
	check(initial)
	t.Log("Compose host overrides and builder reservation verified without changing the running workload")
}

// An out-of-band Docker update leaves the immutable allocation label behind.
// Exercise both activation and later drift with a sleeping fixture. The extra
// admission only takes a lease and never creates another container.
func TestHybridDockerManagedDrift(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	const cpu = 100_000_000
	const reserved = 64 << 20
	const drifted = 96 << 20
	cli, info := startIsolatedWorkload(t, ctx, cpu, reserved)
	before, err := cli.ContainerInspect(ctx, cli.id)
	require.NoError(t, err)
	require.EqualValues(t, reserved, before.HostConfig.Memory)

	c, e, ep, p := fixture(t)
	e.info = info
	c.open = func(*portainer.Endpoint) (engine, error) { return cli, nil }
	e.usage.CPU.Total = resourcemetrics.Number(float64(info.NCPU))
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	e.usage.Memory.Total = resourcemetrics.Number(float64(info.MemTotal))
	e.usage.Memory.Used = resourcemetrics.Number(float64(info.MemTotal) / 4)
	p.Rules = nil
	p.CPUWeights, p.MemoryReservation = false, false

	setRAM := func(ram int64) {
		t.Helper()
		cfg := container.UpdateConfig{Resources: container.Resources{Memory: ram}}
		if info.SwapLimit {
			cfg.MemorySwap = ram
		}
		_, err := cli.ContainerUpdate(ctx, cli.id, cfg)
		require.NoError(t, err)
	}
	setRAM(drifted)
	p.Mode = "observe"
	_, err = c.Request(ctx, ep, &Change{Policy: p}, false)
	require.NoError(t, err)
	entry, _ := c.hosts.Load(info.ID)
	h := entry.(*host)
	c.tick(ctx, info.ID, h)
	p.Mode = "hybrid"
	_, err = c.Request(ctx, ep, &Change{Revision: h.Revision, Policy: p}, false)
	require.NoError(t, err)

	check := func(stage string, ram int64) {
		t.Helper()
		c.tick(ctx, info.ID, h)
		require.Len(t, h.workloads, 1)
		require.True(t, h.workloads[0].Managed)
		require.Equal(t, ram, h.workloads[0].Current.Memory)
		a, err := runtimepolicy.BeginCreate(ctx, cli, portainer.DefaultRuntimeResourcePolicy())
		if ram > reserved {
			if a != nil {
				a.Close()
			}
			require.Error(t, err, stage)
			require.Contains(t, strings.ToLower(h.message+" "+err.Error()), "allocation")
		} else {
			require.NoError(t, err, stage)
			require.NotNil(t, a)
			defer a.Close()
			host := &container.HostConfig{Resources: container.Resources{Memory: 64 << 20, NanoCPUs: cpu}}
			require.NoError(t, a.ApplyTo(host, map[string]string{}, 1, "candidate", "", ""))
			require.NoError(t, a.ReserveDeployment())
		}
		item, err := cli.ContainerInspect(ctx, cli.id)
		require.NoError(t, err)
		require.True(t, item.State.Running)
		require.Equal(t, before.State.StartedAt, item.State.StartedAt)
		require.Equal(t, before.RestartCount, item.RestartCount)
		require.Equal(t, before.Config.Labels[runtimepolicy.Label], item.Config.Labels[runtimepolicy.Label])
		require.Equal(t, ram, item.HostConfig.Memory)
		if info.CgroupVersion == "2" {
			out, err := exec.CommandContext(ctx, "docker", "exec", cli.id, "cat", "/sys/fs/cgroup/memory.max").CombinedOutput()
			require.NoError(t, err, string(out))
			require.Equal(t, fmt.Sprint(ram), strings.TrimSpace(string(out)))
		}
		t.Logf("%s: label=%d MiB, live=%d MiB, admission blocked=%t, no restart", stage, reserved>>20, ram>>20, ram > reserved)
	}
	check("activation", drifted)
	setRAM(reserved)
	check("verified repair", reserved)
	setRAM(drifted)
	check("later drift", drifted)
}
