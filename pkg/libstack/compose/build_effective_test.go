package compose

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

type buildTestHost struct {
	info system.Info
}

func (h *buildTestHost) Info(context.Context) (system.Info, error) { return h.info, nil }
func (h *buildTestHost) ContainerList(context.Context, container.ListOptions) ([]container.Summary, error) {
	return nil, nil
}

func TestBuildCapacityWakeRechecksGlobalAndDaemonLimits(t *testing.T) {
	// Avoid reusing a lock channel from a previous synctest bubble.
	daemonID := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		info := buildHost()
		info.ID = daemonID
		defer runtimepolicy.RemoveGate(info.ID)
		host := &buildTestHost{info: info}
		global := portainer.DefaultComposeBuildPolicy()
		global.MaxConcurrentBuilds = 4
		d := NewComposeDeployer()
		d.GetBuildPolicy = func() (portainer.ComposeBuildPolicy, error) { return global, nil }
		p := runtimepolicy.DefaultAdaptivePolicy()
		p.Mode = "hybrid"
		runtimepolicy.SetGate(info.ID, p, time.Now(), "normal", 10000)
		q := &hostBuildQueue{changed: make(chan struct{})}
		project := &types.Project{}
		type result struct {
			policy  portainer.ComposeBuildPolicy
			budget  buildBudget
			err     error
			release func()
		}
		first, second := make(chan result, 1), make(chan result, 1)
		enter := func(ctx context.Context, done chan<- result) {
			var plan runtimepolicy.BuildPlan
			var releaseResources func()
			read := func() (portainer.ComposeBuildPolicy, error) {
				var err error
				plan, err = d.buildPlan(info.ID, project)
				return plan.Build, err
			}
			release, applied, budget, err := q.acquireWithBudget(ctx, read, info, nil, func(_ portainer.ComposeBuildPolicy, b buildBudget, _ bool) error {
				var err error
				releaseResources, err = runtimepolicy.ReserveBuild(ctx, host, info, plan.Runtime, b.nanoCPUs(), b.Memory)
				return err
			})
			done <- result{applied, budget, err, func() {
				releaseResources()
				release()
			}}
		}
		go enter(t.Context(), first)
		synctest.Wait()
		require.Empty(t, first)
		release, ok := runtimepolicy.TryLockHost(info.ID)
		require.True(t, ok)
		release()
		go enter(t.Context(), second)
		synctest.Wait()
		// A new global CPU limit is stricter than the new host CPU cap.
		// The host memory and slot limits are stricter than the global ones.
		global.CPUPercent = 15
		p.Overrides = runtimepolicy.Overrides{BuildCPUPercent: 20, BuildMemoryPercent: 25, MaxConcurrentBuilds: 1}
		runtimepolicy.SetGate(info.ID, p, time.Now(), "normal", 27000)
		active := <-first
		require.NoError(t, active.err)
		require.Equal(t, 15, active.policy.CPUPercent)
		require.Equal(t, 25, active.policy.MemoryPercent)
		require.Equal(t, 1, active.policy.MaxConcurrentBuilds)
		require.Equal(t, info.MemTotal/100*25, active.budget.Memory)
		synctest.Wait()
		require.Empty(t, second)
		cpu, memory := runtimepolicy.ActiveBuildBudget(info.ID)
		require.Equal(t, active.budget.nanoCPUs(), cpu)
		require.Equal(t, active.budget.Memory, memory)
		active.release()
		next := <-second
		require.NoError(t, next.err)
		require.Equal(t, active.budget, next.budget)
		next.release()
		cpu, memory = runtimepolicy.ActiveBuildBudget(info.ID)
		require.Zero(t, cpu)
		require.Zero(t, memory)
	})
}

func TestBuildShortageCancellationReleasesQueueHead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := buildHost()
		info.ID = t.Name()
		defer runtimepolicy.RemoveGate(info.ID)
		p := runtimepolicy.DefaultAdaptivePolicy()
		p.Mode = "static"
		runtimepolicy.SetGate(info.ID, p, time.Now(), "normal", 600)
		q := &hostBuildQueue{changed: make(chan struct{})}
		read := func() (portainer.ComposeBuildPolicy, error) { return portainer.DefaultComposeBuildPolicy(), nil }
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, _, err := q.acquire(ctx, read, info, func(_ portainer.ComposeBuildPolicy, b buildBudget, _ bool) error {
				return runtimepolicy.CheckBuildCapacity(info, portainer.RuntimeResourcePolicy{}, b.nanoCPUs(), b.Memory)
			})
			done <- err
		}()
		synctest.Wait()
		require.Empty(t, done)
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
		require.Empty(t, q.waiters)
	})
}

func TestBuildRejectsChangedAgentOrPolicyBeforeUsingBuilder(t *testing.T) {
	info := buildHost()
	info.ID = t.Name()
	defer runtimepolicy.RemoveGate(info.ID)
	host := &buildTestHost{info: info}
	global := portainer.DefaultComposeBuildPolicy()
	d := NewComposeDeployer()
	d.GetBuildPolicy = func() (portainer.ComposeBuildPolicy, error) { return global, nil }
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "static"
	runtimepolicy.SetGate(info.ID, p, time.Now(), "normal", 28000)
	project := &types.Project{}
	plan, err := d.buildPlan(info.ID, project)
	require.NoError(t, err)
	verify := func() error { return d.verifyBuildPlan(t.Context(), host, info, project, plan) }
	require.NoError(t, verify())
	host.info.ID = "new-daemon"
	require.ErrorContains(t, verify(), "host or capacity changed")
	host.info = info
	global.UseLegacyBuild = true
	err = verify()
	require.ErrorContains(t, err, "policy changed")
	require.False(t, errors.Is(err, errLegacyBuildSelected), "no fallback to an unmanaged builder during setup")
	global.UseLegacyBuild = false
	p.Overrides.BuildCPUPercent = 10
	runtimepolicy.SetGate(info.ID, p, time.Now(), "normal", 28000)
	require.ErrorContains(t, verify(), "policy changed")
}
