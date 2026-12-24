package compose

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/cli/cli/command"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/stretchr/testify/require"
)

func TestBuildPolicyRejectsPrivilegedBuildAndSkipsImageOnlyStacks(t *testing.T) {
	c := NewComposeDeployer()
	for _, config := range []*types.BuildConfig{
		{Privileged: true}, {Entitlements: []string{"security.insecure"}},
	} {
		project := &types.Project{Services: types.Services{"app": {Name: "app", Build: config}}}
		// Nil clients prove rejection happens before any Docker or build operation.
		_, err := c.managedBuild(t.Context(), nil, nil, project)
		require.ErrorContains(t, err, "not permitted")
	}
	project := &types.Project{Services: types.Services{"app": {Image: "app:existing"}}}
	cleanup, err := c.managedBuild(t.Context(), nil, nil, project)
	require.NoError(t, err)
	cleanup()
}

func TestBuildPolicyNeverFallsBackToLegacyBuilder(t *testing.T) {
	t.Setenv("DOCKER_BUILDKIT", "0")
	cli, err := command.NewDockerCli()
	require.NoError(t, err)
	project := &types.Project{Services: types.Services{"app": {Name: "app", Build: &types.BuildConfig{Context: "."}}}}
	// No Compose client is supplied: a legacy Build call would panic.
	_, err = NewComposeDeployer().managedBuild(t.Context(), cli, nil, project)
	require.ErrorContains(t, err, "require BuildKit")
}

func buildHost() system.Info {
	return system.Info{CgroupVersion: "2", SecurityOptions: []string{"name=cgroupns"}, ID: "same-daemon", OSType: "linux", NCPU: 16, MemTotal: 32 * 1024 * 1024 * 1024,
		MemoryLimit: true, SwapLimit: true, CPUCfsQuota: true, CPUCfsPeriod: true}
}

func TestBuildBudgetUsesTotalHostCapacityAndHardCeiling(t *testing.T) {
	p := portainer.DefaultComposeBuildPolicy()
	b, err := calculateBuildBudget(buildHost(), p)
	require.NoError(t, err)
	require.Equal(t, int64(800000), b.Quota) // eight CPUs per 100ms period
	require.LessOrEqual(t, b.Memory, int64(16*1024*1024*1024))
	require.Less(t, int64(16*1024*1024*1024)-b.Memory, int64(100))
	h := buildHost()
	h.NCPU = 1
	b, err = calculateBuildBudget(h, p)
	require.NoError(t, err)
	require.Equal(t, int64(50000), b.Quota) // fractional CPU, not rounded to one core
	for _, change := range []func(*system.Info){
		func(h *system.Info) { h.ID = "" }, func(h *system.Info) { h.OSType = "windows" },
		func(h *system.Info) { h.CgroupVersion = "1" },
		func(h *system.Info) { h.MemoryLimit = false }, func(h *system.Info) { h.SwapLimit = false },
		func(h *system.Info) { h.CPUCfsQuota = false }, func(h *system.Info) { h.CPUCfsPeriod = false },
		func(h *system.Info) { h.NCPU = 0 }, func(h *system.Info) { h.MemTotal = 1 },
	} {
		h := buildHost()
		change(&h)
		_, err := calculateBuildBudget(h, p)
		require.Error(t, err)
	}
	p.CPUPercent = 51
	_, err = calculateBuildBudget(buildHost(), p)
	require.Error(t, err)
}

func TestBuildImageLeasePreservesComposeTagsAndSeparatesJobs(t *testing.T) {
	original := &types.BuildConfig{Tags: []string{"app:extra"}}
	project := &types.Project{Services: types.Services{"app": {Name: "app", Image: "app:shared", Build: original}}}
	first := leaseBuildImages(project, "first")
	require.Equal(t, first["app"], project.Services["app"].Image)
	require.Equal(t, types.StringList{"app:extra"}, original.Tags)
	require.Contains(t, project.Services["app"].Build.Tags, "app:shared")
	second := leaseBuildImages(project, "second")
	require.NotEqual(t, first["app"], second["app"])
}

func TestBuildCgroupAutomaticConfigurationIsOptInAndNeverAllowsV1(t *testing.T) {
	p := portainer.DefaultComposeBuildPolicy()
	require.False(t, p.AutoConfigureBuilderCgroup)
	h := buildHost()
	h.SecurityOptions = nil
	_, err := calculateBuildBudget(h, p)
	require.NoError(t, err) // Namespace is checked on the actual builder, not just daemon defaults.
	p.AutoConfigureBuilderCgroup = true
	_, err = calculateBuildBudget(h, p)
	require.NoError(t, err)
	h.CgroupVersion = "1"
	_, err = calculateBuildBudget(h, p)
	require.Error(t, err)
}

func TestBuildImageLeaseIncludesBuildDependenciesButLeavesUnusedProfilesAlone(t *testing.T) {
	p := &types.Project{Services: types.Services{"app": {Name: "app", Build: &types.BuildConfig{AdditionalContexts: types.Mapping{"base": "service:base"}}}}, DisabledServices: types.Services{
		"base":   {Name: "base", Image: "base:shared", Build: &types.BuildConfig{}},
		"unused": {Name: "unused", Image: "unused:existing", Build: &types.BuildConfig{}},
	}}
	tags := leaseBuildImages(p, "job")
	require.Contains(t, tags, "base")
	require.Equal(t, tags["base"], p.DisabledServices["base"].Image)
	require.NotContains(t, tags, "unused")
	require.Equal(t, "unused:existing", p.DisabledServices["unused"].Image)
}

func TestBuildLimitsRequireNoSwapAndExactQuota(t *testing.T) {
	b, err := calculateBuildBudget(buildHost(), portainer.DefaultComposeBuildPolicy())
	require.NoError(t, err)
	h := &container.HostConfig{CgroupnsMode: container.CgroupnsModePrivate, Resources: container.Resources{CPUPeriod: 100000, CPUQuota: b.Quota, Memory: b.Memory, MemorySwap: b.Memory}}
	require.True(t, builderResourcesMatch(h, b))
	h.MemorySwap = -1
	require.False(t, builderResourcesMatch(h, b))
	h.MemorySwap = b.Memory
	h.CPUQuota++
	require.False(t, builderResourcesMatch(h, b))
	require.False(t, builderResourcesMatch(nil, b))
}

func TestBuildQueueSerializesAndCancellationReleasesWaiter(t *testing.T) {
	q := &hostBuildQueue{changed: make(chan struct{})}
	p := portainer.DefaultComposeBuildPolicy()
	read := func() (portainer.ComposeBuildPolicy, error) { return p, nil }
	prepare := func(portainer.ComposeBuildPolicy, buildBudget, bool) error { return nil }
	release, _, err := q.acquire(t.Context(), read, buildHost(), prepare)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		_, _, err := q.acquire(ctx, read, buildHost(), func(portainer.ComposeBuildPolicy, buildBudget, bool) error {
			return errors.New("must not start a second build")
		})
		result <- err
	}()
	require.Eventually(t, func() bool { q.mu.Lock(); defer q.mu.Unlock(); return len(q.waiters) == 1 }, time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
	release()
	release() // release is idempotent
	release, _, err = q.acquire(t.Context(), read, buildHost(), prepare)
	require.NoError(t, err)
	release()
}

func TestBuildQueueConcurrentSlotsShareBudgetAndPolicyChangeDrains(t *testing.T) {
	q := &hostBuildQueue{changed: make(chan struct{})}
	p := portainer.DefaultComposeBuildPolicy()
	p.MaxConcurrentBuilds = 2
	var policy atomic.Value
	policy.Store(p)
	read := func() (portainer.ComposeBuildPolicy, error) { return policy.Load().(portainer.ComposeBuildPolicy), nil }
	var budgets []buildBudget
	prepare := func(_ portainer.ComposeBuildPolicy, b buildBudget, _ bool) error {
		budgets = append(budgets, b)
		return nil
	}
	release1, _, err := q.acquire(t.Context(), read, buildHost(), prepare)
	require.NoError(t, err)
	release2, _, err := q.acquire(t.Context(), read, buildHost(), prepare)
	require.NoError(t, err)
	require.Equal(t, budgets[0], budgets[1])
	p.CPUPercent = 25
	p.MemoryPercent = 25
	p.MaxConcurrentBuilds = 1
	policy.Store(p)
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		release, actual, err := q.acquire(t.Context(), read, buildHost(), func(actual portainer.ComposeBuildPolicy, b buildBudget, _ bool) error {
			if actual != p || b.Quota != 400000 {
				return errors.New("queued build used stale policy")
			}
			close(started)
			return nil
		})
		if err == nil {
			if actual != p {
				err = errors.New("incorrect policy")
			}
			release()
		}
		done <- err
	}()
	require.Eventually(t, func() bool { q.mu.Lock(); defer q.mu.Unlock(); return len(q.waiters) == 1 }, time.Second, time.Millisecond)
	release1()
	select {
	case <-started:
		t.Fatal("policy changed while another build was running")
	default:
	}
	release2()
	require.NoError(t, <-done)
}

func TestBuildQueueSetupFailureDoesNotBlockLaterBuilds(t *testing.T) {
	q := &hostBuildQueue{changed: make(chan struct{})}
	read := func() (portainer.ComposeBuildPolicy, error) { return portainer.DefaultComposeBuildPolicy(), nil }
	_, _, err := q.acquire(t.Context(), read, buildHost(), func(portainer.ComposeBuildPolicy, buildBudget, bool) error { return errors.New("unsupported limits") })
	require.ErrorContains(t, err, "unsupported limits")
	release, _, err := q.acquire(t.Context(), read, buildHost(), func(_ portainer.ComposeBuildPolicy, _ buildBudget, first bool) error {
		require.True(t, first)
		return nil
	})
	require.NoError(t, err)
	release()
}

func TestBuildBudgetFromAvailableMemory(t *testing.T) {
	p := portainer.DefaultComposeBuildPolicy()
	p.MemoryBasis = portainer.ComposeBuildMemoryBasisAvailable
	p.MemoryPercent = 90

	// Never silently fall back to MemTotal when available-memory mode is selected.
	_, err := calculateBuildBudget(buildHost(), p)
	require.ErrorContains(t, err, "MemAvailable")

	available := int64(8 * 1024 * 1024 * 1024)
	b, err := calculateBuildBudgetFromAvailable(buildHost(), p, available)
	require.NoError(t, err)
	require.Equal(t, int64(800000), b.Quota)
	require.Equal(t, available/100*90, b.Memory)

	// Clamp available memory if it ever exceeds daemon MemTotal.
	host := buildHost()
	clamped, err := calculateBuildBudgetFromAvailable(host, p, host.MemTotal*2)
	require.NoError(t, err)
	require.Equal(t, host.MemTotal/100*90, clamped.Memory)

	// Reject unreadable or below-minimum available memory budgets (fail-closed).
	_, err = calculateBuildBudgetFromAvailable(host, p, 0)
	require.ErrorContains(t, err, "available memory")
	_, err = calculateBuildBudgetFromAvailable(host, p, 6*1024*1024)
	require.ErrorContains(t, err, "below Docker's minimum")

	// Reject percentages above 90% even in available mode.
	p.MemoryPercent = 91
	_, err = calculateBuildBudgetFromAvailable(host, p, available)
	require.Error(t, err)
}

func TestBuildQueueAvailableMemorySharesBatchBudgetAndResamplesWhenIdle(t *testing.T) {
	q := &hostBuildQueue{changed: make(chan struct{})}
	p := portainer.DefaultComposeBuildPolicy()
	p.MemoryBasis = portainer.ComposeBuildMemoryBasisAvailable
	p.MemoryPercent = 80
	p.MaxConcurrentBuilds = 2
	var policy atomic.Value
	policy.Store(p)
	read := func() (portainer.ComposeBuildPolicy, error) {
		return policy.Load().(portainer.ComposeBuildPolicy), nil
	}

	var available atomic.Int64
	available.Store(10 * 1024 * 1024 * 1024)
	var sampleCalls atomic.Int32
	resolve := func(_ context.Context, info system.Info, pol portainer.ComposeBuildPolicy, _ bool) (buildBudget, error) {
		sampleCalls.Add(1)
		return calculateBuildBudgetFromAvailable(info, pol, available.Load())
	}

	var prepared []buildBudget
	prepare := func(_ portainer.ComposeBuildPolicy, b buildBudget, _ bool) error {
		prepared = append(prepared, b)
		return nil
	}

	// First build samples 10 GiB available -> 8 GiB budget.
	release1, _, b1, err := q.acquireWithBudget(t.Context(), read, buildHost(), resolve, prepare)
	require.NoError(t, err)
	require.Equal(t, int32(1), sampleCalls.Load())
	require.Equal(t, int64(10*1024*1024*1024)/100*80, b1.Memory)

	// Host available RAM drops while build 1 is running; concurrent build 2 joins
	// the active shared budget without re-sampling or blocking.
	available.Store(4 * 1024 * 1024 * 1024)
	release2, _, b2, err := q.acquireWithBudget(t.Context(), read, buildHost(), resolve, prepare)
	require.NoError(t, err)
	require.Equal(t, int32(1), sampleCalls.Load())
	require.Equal(t, b1, b2)
	require.Equal(t, b1, prepared[1])

	// Switching memory basis while active drains running builds before starting.
	switched := p
	switched.MemoryBasis = portainer.ComposeBuildMemoryBasisTotal
	switched.MemoryPercent = 40
	policy.Store(switched)
	switchedStarted := make(chan struct{})
	switchedDone := make(chan error, 1)
	go func() {
		release, actual, b, err := q.acquireWithBudget(t.Context(), read, buildHost(), resolve, func(actual portainer.ComposeBuildPolicy, b buildBudget, _ bool) error {
			if actual.MemoryBasis != portainer.ComposeBuildMemoryBasisTotal || b.Memory != buildHost().MemTotal/100*40 {
				return errors.New("switched build did not apply total memory basis")
			}
			close(switchedStarted)
			return nil
		})
		if err == nil {
			if actual.MemoryBasis != portainer.ComposeBuildMemoryBasisTotal || b.Memory != buildHost().MemTotal/100*40 {
				err = errors.New("unexpected switched budget")
			}
			release()
		}
		switchedDone <- err
	}()
	require.Eventually(t, func() bool { q.mu.Lock(); defer q.mu.Unlock(); return len(q.waiters) == 1 }, time.Second, time.Millisecond)
	release1()
	select {
	case <-switchedStarted:
		t.Fatal("memory basis changed while another build was running")
	default:
	}
	release2()
	require.NoError(t, <-switchedDone)

	// Switching back to available mode when idle re-samples the new 4 GiB available RAM.
	policy.Store(p)
	release3, _, b3, err := q.acquireWithBudget(t.Context(), read, buildHost(), resolve, prepare)
	require.NoError(t, err)
	require.Equal(t, int32(2), sampleCalls.Load())
	require.Equal(t, int64(4*1024*1024*1024)/100*80, b3.Memory)
	release3()
}

func TestBuildQueueAvailableMemoryFailureFailsClosedAndUnblocksNextBuild(t *testing.T) {
	q := &hostBuildQueue{changed: make(chan struct{})}
	p := portainer.DefaultComposeBuildPolicy()
	p.MemoryBasis = portainer.ComposeBuildMemoryBasisAvailable
	p.MemoryPercent = 70
	read := func() (portainer.ComposeBuildPolicy, error) { return p, nil }

	_, _, _, err := q.acquireWithBudget(t.Context(), read, buildHost(), func(context.Context, system.Info, portainer.ComposeBuildPolicy, bool) (buildBudget, error) {
		return buildBudget{}, errors.New("cannot read /proc/meminfo")
	}, func(portainer.ComposeBuildPolicy, buildBudget, bool) error {
		return errors.New("prepare must not run when memory probe fails")
	})
	require.ErrorContains(t, err, "cannot read /proc/meminfo")

	release, _, b, err := q.acquireWithBudget(t.Context(), read, buildHost(), func(_ context.Context, info system.Info, pol portainer.ComposeBuildPolicy, first bool) (buildBudget, error) {
		require.True(t, first)
		return calculateBuildBudgetFromAvailable(info, pol, 8*1024*1024*1024)
	}, func(portainer.ComposeBuildPolicy, buildBudget, bool) error {
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, int64(8*1024*1024*1024)/100*70, b.Memory)
	release()
}

func TestBuildQueueCancelledWaiterDuringAvailableMemoryProbe(t *testing.T) {
	q := &hostBuildQueue{changed: make(chan struct{})}
	p := portainer.DefaultComposeBuildPolicy()
	p.MemoryBasis = portainer.ComposeBuildMemoryBasisAvailable
	p.MemoryPercent = 70
	read := func() (portainer.ComposeBuildPolicy, error) { return p, nil }
	probing, unblock, firstDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(firstDone)
		release, _, _, err := q.acquireWithBudget(context.Background(), read, buildHost(), func(_ context.Context, info system.Info, pol portainer.ComposeBuildPolicy, _ bool) (buildBudget, error) {
			close(probing)
			<-unblock
			return calculateBuildBudgetFromAvailable(info, pol, 8*1024*1024*1024)
		}, func(portainer.ComposeBuildPolicy, buildBudget, bool) error {
			return nil
		})
		if err == nil {
			release()
		}
	}()
	<-probing
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		release, _, _, err := q.acquireWithBudget(ctx, read, buildHost(), func(_ context.Context, info system.Info, pol portainer.ComposeBuildPolicy, _ bool) (buildBudget, error) {
			return calculateBuildBudgetFromAvailable(info, pol, 8*1024*1024*1024)
		}, func(portainer.ComposeBuildPolicy, buildBudget, bool) error {
			return nil
		})
		if err == nil {
			release()
		}
		done <- err
	}()
	timely := false
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.DeadlineExceeded)
		timely = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	<-firstDone
	require.True(t, timely, "cancelled waiter must not block while another job probes host available memory")
}
