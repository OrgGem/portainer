package stacks

import (
	"testing"

	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestQuarantineBlocksManagedVectorActivation(t *testing.T) {
	daemon := t.Name()
	runtimepolicy.SetQuarantines(daemon, []runtimepolicy.Quarantine{{ID: "vector", Name: collectorName}})
	t.Cleanup(func() { runtimepolicy.SetQuarantines(daemon, nil) })
	// Leave Docker nil to ensure the activation path cannot even issue Stop.
	target := dockerApply{reg: collectorRegistration{ContainerID: "vector", HostID: daemon}}
	require.ErrorIs(t, target.activate(t.Context(), false), runtimepolicy.ErrQuarantined)
	require.ErrorIs(t, target.activate(t.Context(), true), runtimepolicy.ErrQuarantined)
	require.False(t, runtimepolicy.IsQuarantined(daemon, "agent"))
}
