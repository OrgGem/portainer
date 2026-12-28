package adaptive

import (
	"errors"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestEffectivePolicyLocalAndAgent(t *testing.T) {
	c, e, ep, p := fixture(t)
	agent := &portainer.Endpoint{Type: portainer.AgentOnDockerEnvironment, ID: 8}
	b := portainer.DefaultComposeBuildPolicy()
	b.MemoryBasis = portainer.ComposeBuildMemoryBasisAvailable
	b.MemoryPercent = 70
	s := &portainer.Settings{ComposeBuildPolicy: &b}
	c.settings = func() (*portainer.Settings, error) { return s, nil }
	p.Overrides = runtimepolicy.Overrides{CPUPercent: 10, BuildMemoryPercent: 55, BuildCPUPercent: 23, DeploymentCooldownSeconds: 45}
	saved, err := c.Request(t.Context(), ep, &Change{Policy: p}, false)
	require.NoError(t, err)
	require.NotNil(t, saved.Effective)
	require.Equal(t, saved.Effective.Global, saved.Effective.Applied)
	require.False(t, saved.Effective.Capacity.Fresh)
	require.Nil(t, saved.Effective.Capacity.RemainingMemoryMiB)
	obj, _ := c.hosts.Load(e.info.ID)
	h := obj.(*host)
	c.tick(t.Context(), e.info.ID, h)
	status, err := c.Request(t.Context(), agent, nil, false)
	require.NoError(t, err)
	require.Equal(t, saved.Revision, status.Revision)
	require.Equal(t, saved.Policy, status.Policy)
	require.Equal(t, 10, status.Effective.Preview.CPUPercent)
	require.Equal(t, 55, status.Effective.Preview.BuildMemoryPercent)
	require.Equal(t, portainer.ComposeBuildMemoryBasisAvailable, status.Effective.Preview.BuildMemoryBasis)
	require.False(t, status.Effective.DeploymentEnabled)
	require.Equal(t, 45, status.Effective.Preview.DeploymentCooldownSeconds)
	require.True(t, status.Effective.Capacity.Fresh, status.Effective.Capacity.Reason)
	require.EqualValues(t, 512, *status.Effective.Capacity.ReservedMemoryMiB)
	require.Equal(t, 0.5, *status.Effective.Capacity.ReservedCPUCores)
	require.Less(t, *status.Effective.Capacity.RemainingMemoryMiB, *status.Effective.Capacity.AvailableMiB)
	require.Empty(t, e.writes)
	invalid := p
	invalid.Overrides.BuildCPUPercent = 40
	b.CPUPercent = 20
	_, err = c.Request(t.Context(), ep, &Change{Revision: 1, Policy: invalid}, false)
	require.ErrorIs(t, err, ErrConflict)
	p.Mode = "static"
	updated, err := c.Request(t.Context(), ep, &Change{Revision: 1, Policy: p}, false)
	require.NoError(t, err)
	require.True(t, updated.Effective.Enforcing)
	require.Equal(t, updated.Effective.Applied, updated.Effective.Preview)
	require.Equal(t, 20, updated.Effective.Applied.BuildCPUPercent)
	require.Equal(t, 23, updated.Policy.Overrides.BuildCPUPercent)
	require.NotEmpty(t, updated.Effective.Warnings)
	require.False(t, updated.Effective.Capacity.Fresh)
	c.settings = func() (*portainer.Settings, error) { return nil, errors.New("unavailable") }
	updated, err = c.Request(t.Context(), ep, &Change{Revision: 2}, true)
	require.NoError(t, err)
	require.Equal(t, "observe", updated.Policy.Mode)
	require.Nil(t, updated.Effective)
	require.Empty(t, e.writes)
}

func TestCapacityHidesInvalidAndStaleInventory(t *testing.T) {
	c, e, ep, p := fixture(t)
	h := activate(t, c, e, ep, p)
	limits := portainer.DefaultRuntimeResourcePolicy()
	h.captureCapacity(e.info, limits, hostBudget{memoryFull: true}, 3000)
	status := h.capacityStatus(e.info, limits)
	require.True(t, status.Fresh)
	require.Contains(t, status.Reason, "Memory is over")
	require.Nil(t, status.RemainingMemoryMiB)
	limits.HostCPUPercent--
	require.False(t, h.capacityStatus(e.info, limits).Fresh)
	h.sample.At = time.Now().Add(-time.Hour)
	require.False(t, h.capacityStatus(e.info, limits).Fresh)
}
