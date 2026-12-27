//go:build linux

package adaptive

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/memorypriority"
	"github.com/stretchr/testify/require"
)

// Exercise real restart settings and signal handling without allocating RAM
// on the test host. The isolated engine can only signal its own disposable ID.
func TestHybridDockerMemoryPriority(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	cli, info := startIsolatedWorkload(t, ctx, 100000000, 64<<20, "sh", "-c", "trap 'exit 0' TERM; while :; do sleep 1; done")
	t.Cleanup(func() { runtimepolicy.SetQuarantines(info.ID, nil) })
	inspect := func() container.InspectResponse {
		item, err := cli.ContainerInspect(ctx, cli.id)
		require.NoError(t, err)
		return item
	}
	before := inspect()
	require.True(t, before.HostConfig.RestartPolicy.IsAlways())
	c, e, ep, p := fixture(t)
	e.info = info
	c.open = func(*portainer.Endpoint) (engine, error) { return cli, nil }
	e.usage.CPU.Total = resourcemetrics.Number(float64(info.NCPU))
	e.usage.CPU.Used = resourcemetrics.Number(.1)
	e.usage.Memory.Total = resourcemetrics.Number(float64(info.MemTotal))
	e.usage.Memory.Used = resourcemetrics.Number(float64(info.MemTotal) * .75)
	c.memory = func(context.Context, *portainer.Endpoint) (resourcemetrics.MemorySnapshot, error) {
		return resourcemetrics.MemorySnapshot{Total: info.MemTotal, Available: info.MemTotal / 4}, nil
	}
	total := info.MemTotal >> 20
	m := memorypriority.Policy{Mode: "observe", ThresholdsMiB: memorypriority.Thresholds{Standard: total / 2, Priority: total / 3, LastResort: total / 8, RecoverAbove: total * 2 / 3}, RecoveryStableSeconds: 60,
		KeepOrder: []memorypriority.Rule{{Target: memorypriority.Target{Scope: "container", Value: strings.TrimPrefix(before.Name, "/")}, Tier: "standard"}}}
	p.MinAvailableMiB = 128
	p.Rules = nil
	p.MemoryProtection = &m
	_, err := c.Request(ctx, ep, &Change{Policy: p}, false)
	require.NoError(t, err)
	obj, _ := c.hosts.Load(info.ID)
	h := obj.(*host)
	c.tick(ctx, info.ID, h)
	require.Equal(t, cli.id, h.protection.NextID, h.message)
	observed := inspect()
	require.True(t, observed.State.Running)
	require.True(t, observed.HostConfig.RestartPolicy.IsAlways())
	require.Equal(t, before.State.StartedAt, observed.State.StartedAt)
	enforcing := m
	enforcing.Mode = "enforce"
	p.MemoryProtection = &enforcing
	p.Mode = "hybrid"
	_, err = c.Request(ctx, ep, &Change{Revision: h.Revision, Policy: p, MemoryInventoryToken: h.protection.InventoryToken}, false)
	require.NoError(t, err)
	c.tick(ctx, info.ID, h)
	require.True(t, runtimepolicy.IsQuarantined(info.ID, cli.id), h.message)
	require.ErrorIs(t, runtimepolicy.CheckQuarantine(info.ID, runtimepolicy.Quarantine{ID: cli.id}), runtimepolicy.ErrQuarantined)
	require.Eventually(t, func() bool {
		v, err := cli.ContainerInspect(ctx, cli.id)
		return err == nil && stoppedForMemory(v, cli.id)
	}, 20*time.Second, 300*time.Millisecond, h.protection.Message)
	c.tick(ctx, info.ID, h)
	require.Equal(t, "stopped", h.MemoryState.Quarantined[cli.id].Phase)
	after := inspect()
	require.Zero(t, after.State.ExitCode)
	require.Equal(t, before.RestartCount, after.RestartCount)
	require.Equal(t, before.State.StartedAt, after.State.StartedAt)
	_, err = c.Request(ctx, ep, &Change{Revision: h.Revision, ReleaseID: cli.id}, false)
	require.NoError(t, err)
	require.False(t, runtimepolicy.IsQuarantined(info.ID, cli.id))
	require.True(t, stoppedForMemory(inspect(), cli.id))
	t.Log("Observe kept original process, Hybrid disabled restart and exited via SIGTERM. Release left workload stopped.")
}
