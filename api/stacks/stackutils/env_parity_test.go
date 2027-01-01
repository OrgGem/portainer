package stackutils_test

import (
	"os"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/portainer/portainer/pkg/libstack"
	"github.com/portainer/portainer/pkg/libstack/compose"

	composeloader "github.com/compose-spec/compose-go/v2/loader"
	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// The validator must interpolate a Compose file exactly as the deployer does.
func TestValidationInterpolatesLikeTheDeployment(t *testing.T) {
	t.Setenv("ONLY_SERVER", "server")
	t.Setenv("PORTAINER_PARITY", "server")
	t.Setenv("COMPOSE_PARITY", "compose")

	const yml = `services:
  a:
    image: alpine
    labels:
      server: "${ONLY_SERVER:-unset}"
      portainer: "${PORTAINER_PARITY:-unset}"
      compose: "${COMPOSE_PARITY:-unset}"
      file: "${FROM_FILE:-unset}"
      stack: "${FROM_STACK:-unset}"
`
	for name, vars := range map[string][]portainer.Pair{
		"default env file": nil,
		"stack variables": {
			{Name: "FROM_STACK", Value: "${ONLY_SERVER:+leaked}${FROM_FILE}"},
			{Name: "PORTAINER_PARITY", Value: "stack"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file := filesystem.JoinPaths(dir, "docker-compose.yml")
			require.NoError(t, os.WriteFile(file, []byte(yml), 0o600))
			require.NoError(t, os.WriteFile(filesystem.JoinPaths(dir, ".env"), []byte("FROM_FILE=${ONLY_SERVER:-file}\n"), 0o600))
			stack := &portainer.Stack{Type: portainer.DockerComposeStack, ProjectPath: dir, EntryPoint: "docker-compose.yml", Env: vars}

			options := libstack.Options{ProjectName: "app", ProjectDir: dir}
			if len(vars) > 0 {
				var content strings.Builder
				require.NoError(t, stackutils.WriteEnvFile(&content, stack))
				options.EnvFilePath = filesystem.JoinPaths(dir, "stack.env")
				require.NoError(t, os.WriteFile(options.EnvFilePath, []byte(content.String()), 0o600))
			}
			out, err := compose.NewComposeDeployer().Config(t.Context(), []string{file}, options)
			require.NoError(t, err)
			var deployed struct {
				Services map[string]struct {
					Labels map[string]string `yaml:"labels"`
				} `yaml:"services"`
			}
			require.NoError(t, yaml.Unmarshal(out, &deployed))

			env, err := stackutils.BuildEnvMap(stack)
			require.NoError(t, err)
			validated, err := composeloader.LoadWithContext(t.Context(), composetypes.ConfigDetails{
				ConfigFiles: []composetypes.ConfigFile{{Content: []byte(yml)}},
				Environment: env,
				WorkingDir:  dir,
			}, func(o *composeloader.Options) { o.SetProjectName("app", true) })
			require.NoError(t, err)

			require.Equal(t, deployed.Services["a"].Labels, map[string]string(validated.Services["a"].Labels))
			require.Equal(t, "unset", validated.Services["a"].Labels["server"])
		})
	}
}

// Neither a variable the deployment cannot see nor the Swarm rules may hide a
// forbidden setting from validation.
func TestValidationSeesHiddenSettings(t *testing.T) {
	dir := t.TempDir()
	stack := &portainer.Stack{
		Type: portainer.DockerComposeStack, Name: "app", ProjectPath: dir, EntryPoint: "docker-compose.yml",
		Env: []portainer.Pair{{Name: "PRIV", Value: "${PATH:+false}"}},
	}
	env, err := stackutils.BuildEnvMap(stack)
	require.NoError(t, err)

	for yml, want := range map[string]string{
		"    pid: ${PATH:-host}\n":        "pid host",
		"    privileged: ${PRIV:-true}\n": "privileged mode",
	} {
		err := stackutils.IsValidStackFile(t.Context(), stackutils.StackFileValidationConfig{
			Content:          []byte("services:\n  a:\n    image: alpine\n    network_mode: none\n" + yml),
			SecuritySettings: &portainer.EndpointSecuritySettings{},
			Env:              env, WorkingDir: dir, ProjectPath: dir, StackName: "app",
		})
		require.ErrorContains(t, err, want)
	}

	stack.Type = portainer.DockerSwarmStack
	stack.Env = []portainer.Pair{{Name: "QUOTED", Value: `"kept as written"`}}
	env, err = stackutils.BuildEnvMap(stack)
	require.NoError(t, err)
	require.Equal(t, `"kept as written"`, env["QUOTED"])
	require.NotContains(t, env, "PATH")
}
