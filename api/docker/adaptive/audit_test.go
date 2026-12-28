package adaptive

import (
	"testing"

	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/memorypriority"
	"github.com/stretchr/testify/require"
)

func TestAuditSeparatesObserveOnlyFromAppliedLimits(t *testing.T) {
	before := runtimepolicy.DefaultAdaptivePolicy()
	after := before
	after.Mode = "observe"
	after.ReserveMemory = 35
	after.Overrides.BuildMemoryPercent = 15
	after.MemoryProtection = &memorypriority.Policy{Mode: "observe", KeepOrder: []memorypriority.Rule{{Tier: "priority"}}}
	row := audit.Event{}
	diffPolicy(&row, before, after)
	require.Equal(t, audit.Change{Before: "inherit", After: "observe"}, row.Changes["mode"])
	require.Equal(t, audit.Change{Before: "20", After: "35"}, row.Changes["reserveMemoryPercent"])
	require.Equal(t, audit.Change{After: "changed"}, row.Changes["memoryKeepOrder"])
	require.Equal(t, "15", row.Changes["buildMemoryPercent"].After)
	require.NotContains(t, row.Changes, "memoryBytes")
	require.Empty(t, row.ContainerID)
	h := host{saved: saved{Policy: after, Revision: 9, Owner: 8}}
	system := h.resourceEvent("test-daemon", "container.quarantine", "abc", "db", "unknown")
	require.Equal(t, "system", system.Actor.Type)
	require.Equal(t, 8, system.EnvironmentID)
	require.Equal(t, "test-daemon", system.HostID)
	require.Equal(t, "abc", system.ContainerID)
	require.Equal(t, "9", system.Revision)
}
