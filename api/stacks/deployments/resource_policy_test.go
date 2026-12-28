package deployments

import (
	"context"
	"errors"
	"testing"

	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

type deploymentHost struct {
	runtimepolicy.Client
	daemon string
}

func (d deploymentHost) Info(context.Context) (system.Info, error) {
	return system.Info{ID: d.daemon, OSType: "linux"}, nil
}

type policyCompose struct {
	portainer.ComposeStackManager
	host   deploymentHost
	onPull func()
	upErr  error
}

func (m *policyCompose) Pull(ctx context.Context, _ *portainer.Stack, _ *portainer.Endpoint, _ portainer.ComposeOptions) error {
	if err := runtimepolicy.AdmitComposePhase(ctx, m.host); err != nil {
		return err
	}
	if m.onPull != nil {
		m.onPull()
	}
	return nil
}
func (m *policyCompose) Up(ctx context.Context, _ *portainer.Stack, _ *portainer.Endpoint, _ portainer.ComposeUpOptions) error {
	if err := runtimepolicy.AdmitComposePhase(ctx, m.host); err != nil {
		return err
	}
	return m.upErr
}

func TestDeploymentSettingsCoverLocalAndAgentAliases(t *testing.T) {
	db, _ := setupRedeployStore(t, portainer.DockerComposeStack, 71)
	manager := &policyCompose{host: deploymentHost{daemon: t.Name()}}
	deployer := NewStackDeployer(nil, manager, nil, nil, db)
	local := &portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment}
	agent := &portainer.Endpoint{ID: 3, Type: portainer.AgentOnDockerEnvironment}
	deploy := func(id portainer.StackID, ep *portainer.Endpoint, pull bool) error {
		return deployer.DeployComposeStack(t.Context(), &portainer.Stack{ID: id}, ep, nil, false, pull, true)
	}
	manager.onPull = func() { require.NoError(t, deploy(2, agent, false)) }
	require.NoError(t, deploy(1, local, true))
	settings := &portainer.Settings{DeploymentPolicy: &portainer.DeploymentPolicy{Enabled: true, MaxConcurrentDeployments: 1}}
	require.NoError(t, db.Settings().UpdateSettings(settings))
	manager.onPull = func() { require.ErrorContains(t, deploy(2, agent, false), "concurrent deployments") }
	manager.upErr = errors.New("failed Up")
	require.ErrorIs(t, deploy(1, local, true), manager.upErr)
	manager.upErr = nil
	manager.onPull = nil
	require.NoError(t, deploy(2, agent, true))
	settings.DeploymentPolicy.CooldownSeconds = 60
	require.NoError(t, db.Settings().UpdateSettings(settings))
	require.ErrorContains(t, deploy(1, local, false), "cooldown")
	settings.DeploymentPolicy.Enabled = false
	require.NoError(t, db.Settings().UpdateSettings(settings))
	require.NoError(t, deploy(1, local, true))
}
