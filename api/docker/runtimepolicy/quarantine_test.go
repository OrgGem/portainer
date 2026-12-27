package runtimepolicy

import (
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	"github.com/portainer/portainer/pkg/memorypriority"
	"github.com/stretchr/testify/require"
)

func TestQuarantineSurvivesGateRemoval(t *testing.T) {
	daemon := t.Name()
	q := Quarantine{ID: "exact", Name: "/billing-api-1", Stack: "billing", Service: "api"}
	entries := []Quarantine{q}
	SetQuarantines(daemon, entries)
	t.Cleanup(func() { SetQuarantines(daemon, nil) })
	entries[0].ID = "caller-mutated"
	RemoveGate(daemon)
	require.True(t, HasQuarantineGuard())
	require.True(t, TracksDeployments())
	require.True(t, IsQuarantined(daemon, "exact"))
	require.False(t, IsQuarantined(daemon, "ex"))
	require.False(t, IsQuarantined("other", "exact"))
	require.NoError(t, CheckQuarantine("other", q))
	for _, target := range []Quarantine{
		{ID: "exact", Name: "renamed"},
		{ID: "replacement", Name: "billing-api-1"},
		{Stack: "billing", Service: "api"},
		{Stack: "billing"},
	} {
		require.ErrorIs(t, CheckQuarantine(daemon, target), ErrQuarantined)
		hold, err := BeginLifecycle(t.Context(), daemon, target)
		require.ErrorIs(t, err, ErrQuarantined)
		require.Nil(t, hold)
	}
	for _, target := range []Quarantine{
		{ID: "sibling", Name: "billing-api-2", Stack: "billing", Service: "api"},
		{Stack: "second", Service: "api"},
		{Stack: "billing", Service: "frontend"},
	} {
		require.NoError(t, CheckQuarantine(daemon, target))
	}
	a := registerUnmetered(system.Info{ID: daemon})
	require.True(t, a.TrackingOnly())
	defer a.Close()
	require.ErrorIs(t, a.ApplyTo(nil, nil, 1, "", "billing", "api"), ErrQuarantined)
	current := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: q.ID, Name: q.Name, HostConfig: &container.HostConfig{}},
		Config:            &container.Config{},
	}
	_, err := a.CheckManualUpdate(system.Info{ID: daemon}, a.policy, current, &container.Resources{Memory: 1024})
	require.ErrorIs(t, err, ErrQuarantined)
	a.Close()
	require.False(t, WaitingForDeployments(daemon, time.Now()))
	SetQuarantines(daemon, nil)
	require.NoError(t, CheckQuarantine(daemon, q))
	require.False(t, GuardsHost(daemon))
}

func TestQuarantineLifecycleSnapshot(t *testing.T) {
	daemon := t.Name()
	hold, err := BeginLifecycle(t.Context(), daemon, Quarantine{ID: "vector", Name: "portainer-vector"})
	require.NoError(t, err)
	defer hold.Close()
	release, ok := TryLockHost(daemon)
	require.True(t, ok, "slow Vector activation must not block the sampler")
	release()
	snapshot := SnapshotDeployments(daemon)
	hold.Close()
	require.True(t, snapshot.Covers(container.Summary{ID: "vector"}))
	require.True(t, snapshot.Covers(container.Summary{ID: "replacement", Names: []string{"/portainer-vector"}}))
	require.False(t, snapshot.Covers(container.Summary{ID: "agent", Names: []string{"/portainer-agent"}}))
	require.False(t, SnapshotDeployments(daemon).Covers(container.Summary{ID: "vector"}))
	project, err := BeginLifecycle(t.Context(), daemon, Quarantine{Stack: "billing"})
	require.NoError(t, err)
	defer project.Close()
	item := container.Summary{Labels: map[string]string{"com.docker.compose.project": "billing", "com.docker.compose.service": "web"}}
	require.True(t, SnapshotDeployments(daemon).Covers(item))
	require.False(t, SnapshotDeployments("other").Covers(item))
}

func TestQuarantineGuardOnlyEnforceOrExistingIncident(t *testing.T) {
	daemon := t.Name()
	p := DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	p.MemoryProtection = &memorypriority.Policy{Mode: "observe"}
	SetGate(daemon, p, time.Now(), "normal", 4096)
	t.Cleanup(func() { RemoveGate(daemon) })
	require.False(t, GuardsHost(daemon))
	p.MemoryProtection = &memorypriority.Policy{Mode: "enforce"}
	SetGate(daemon, p, time.Now(), "normal", 4096)
	require.True(t, GuardsHost(daemon))
	require.True(t, HasQuarantineGuard())
	RemoveGate(daemon)
	require.False(t, GuardsHost(daemon))
}
