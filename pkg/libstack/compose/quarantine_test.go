package compose

import (
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestQuarantineComposeScope(t *testing.T) {
	daemon := t.Name()
	runtimepolicy.SetQuarantines(daemon, []runtimepolicy.Quarantine{{ID: "1", Name: "billing-api-1", Stack: "billing", Service: "api"}})
	t.Cleanup(func() { runtimepolicy.SetQuarantines(daemon, nil) })
	project := &types.Project{Name: "billing", Services: types.Services{"api": {}}}
	require.ErrorIs(t, checkProjectQuarantine(daemon, project, false), runtimepolicy.ErrQuarantined)
	require.NoError(t, checkProjectQuarantine("other", project, true))
	project.Services = types.Services{"frontend": {}}
	require.NoError(t, checkProjectQuarantine(daemon, project, false))
	require.ErrorIs(t, checkProjectQuarantine(daemon, project, true), runtimepolicy.ErrQuarantined)
	project.Services = types.Services{"renamed": {ContainerName: "billing-api-1"}}
	require.ErrorIs(t, checkProjectQuarantine(daemon, project, false), runtimepolicy.ErrQuarantined)
}

func TestQuarantineComposeDeployRejectsBeforeUp(t *testing.T) {
	path := createFile(t, t.TempDir(), "compose.yml", "services:\n  api:\n    image: alpine\n")
	deployer, up, opts := runtimeTestDeployer(t)
	deployer.GetRuntimePolicy = nil
	daemon := t.Name()
	runtimepolicy.SetQuarantines(daemon, []runtimepolicy.Quarantine{{ID: "old", Name: "runtime-api-1", Stack: "runtime", Service: "api"}})
	t.Cleanup(func() { runtimepolicy.SetQuarantines(daemon, nil) })
	require.ErrorIs(t, deployer.Deploy(t.Context(), []string{path}, opts), runtimepolicy.ErrQuarantined)
	require.Nil(t, up.project)
	runtimepolicy.SetQuarantines(daemon, nil)
	require.NoError(t, deployer.Deploy(t.Context(), []string{path}, opts))
	require.Equal(t, []string{"api"}, up.project.ServiceNames())
}
