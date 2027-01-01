package stackutils_test

import (
	"os"
	"path"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/stacks/stackutils"

	"github.com/stretchr/testify/require"
)

// Each case was accepted although the deployment got something else.
func TestValidationSeesWhatIsDeployed(t *testing.T) {
	const privileged = "services:\n  s:\n    image: alpine\n    privileged: true\n"
	const harmless = "services:\n  s:\n    image: alpine\n"
	extends := func(file string) string {
		return "services:\n  a:\n    extends: {file: " + file + ", service: s}\n    network_mode: none\n"
	}

	type stackCase struct {
		name  string
		swarm bool
		files map[string]string
		// The first entry is the entry point, the rest are additional files.
		stack []string
		env   []portainer.Pair
		err   string
	}

	for _, tc := range []stackCase{
		{
			name:  "swarm ignores a second document that resets a bind mount",
			swarm: true,
			files: map[string]string{"c.yml": "services:\n  a:\n    image: alpine\n    network_mode: none\n    volumes: ['/:/host']\n---\nservices:\n  a:\n    volumes: !reset []\n"},
			stack: []string{"c.yml"},
			err:   "bind-mount disabled",
		},
		{
			name:  "swarm ignores a reset of added capabilities",
			swarm: true,
			files: map[string]string{"c.yml": "services:\n  a:\n    image: alpine\n    cap_add: [SYS_ADMIN]\n---\nservices:\n  a:\n    cap_add: !reset []\n"},
			stack: []string{"c.yml"},
			err:   "container capabilities disabled",
		},
		{
			name:  "swarm has no COMPOSE_PROJECT_NAME",
			swarm: true,
			files: map[string]string{"c.yml": "services:\n  a:\n    image: alpine\n    network_mode: none\n    volumes: ['${COMPOSE_PROJECT_NAME:-/}:/host']\n"},
			stack: []string{"c.yml"},
			err:   "bind-mount disabled",
		},
		{
			name:  "swarm env file leaves the project through a variable",
			swarm: true,
			files: map[string]string{"c.yml": "services:\n  a:\n    image: alpine\n    env_file: ${FILE}\n"},
			stack: []string{"c.yml"},
			env:   []portainer.Pair{{Name: "FILE", Value: "../../../../../../etc/environment"}},
			err:   "reading a file from the host",
		},
		{
			name:  "extends a file above the entry point",
			files: map[string]string{"sub/c.yml": extends("../base.yml"), "sub/base.yml": harmless, "base.yml": privileged},
			stack: []string{"sub/c.yml"},
			err:   "privileged mode disabled",
		},
		{
			name:  "extends inside an extended file is relative to that file",
			files: map[string]string{"c.yml": extends("lib/a.yml"), "lib/a.yml": "services:\n  s:\n    extends: {file: b.yml, service: s}\n", "lib/b.yml": privileged, "b.yml": harmless},
			stack: []string{"c.yml"},
			err:   "privileged mode disabled",
		},
		{
			name:  "nested extends leaves the project",
			files: map[string]string{"c.yml": extends("lib/a.yml"), "lib/a.yml": "services:\n  s:\n    extends: {file: ../../outside.yml, service: s}\n"},
			stack: []string{"c.yml"},
			err:   "reading a file from the host",
		},
		{
			name:  "extends the env file written at deployment",
			files: map[string]string{"c.yml": extends("stack.env"), "stack.env": harmless},
			stack: []string{"c.yml"},
			env:   []portainer.Pair{{Name: "services", Value: "{s: {image: alpine, privileged: true}}"}},
			err:   "written at deployment",
		},
		{
			name:  "a variable hides which file is extended",
			files: map[string]string{"c.yml": extends("'ok.yml${COMPOSE_PROJECT_NAME:+/../stack.env}'"), "ok.yml": harmless, "stack.env": harmless},
			stack: []string{"c.yml"},
			err:   "written at deployment",
		},
		{
			name:  "a nested reference starts at the home directory",
			files: map[string]string{"c.yml": extends("lib/a.yml"), "lib/a.yml": "services:\n  s:\n    extends: {file: '~/../x.yml', service: s}\n"},
			stack: []string{"c.yml"},
			err:   "reading a file from the host",
		},
		{
			name:  "a directory named like the home directory",
			files: map[string]string{"c.yml": extends("'./~/a.yml'"), "~/a.yml": "services:\n  s:\n    extends: {file: ../base.yml, service: s}\n", "base.yml": privileged},
			stack: []string{"c.yml"},
			err:   "privileged mode disabled",
		},
		{
			name:  "reset before a merge key changes which file is extended",
			files: map[string]string{"c.yml": "x-a: &a {file: stack.env}\nservices:\n  a:\n    extends:\n      <<: *a\n      file: !reset ok.yml\n      service: s\n    network_mode: none\n", "ok.yml": harmless, "stack.env": harmless},
			stack: []string{"c.yml"},
			err:   "written at deployment",
		},
		{
			name:  "reset before a merge key reads outside the project",
			files: map[string]string{"c.yml": "x-a: &a {file: ../outside.yml}\nservices:\n  a:\n    extends:\n      <<: *a\n      file: !reset ok.yml\n      service: s\n", "ok.yml": harmless},
			stack: []string{"c.yml"},
			err:   "reading a file from the host",
		},
		{
			name:  "a later document resets the include of an earlier one",
			files: map[string]string{"c.yml": "include: [o.yml]\nservices:\n  a:\n    image: alpine\n---\ninclude: !reset []\n", "o.yml": privileged},
			stack: []string{"c.yml"},
			err:   "include is disabled",
		},
		{
			name:  "the env file written at deployment is not a Compose file",
			files: map[string]string{"stack.env": harmless},
			stack: []string{"stack.env"},
			err:   "written at deployment",
		},
		{
			name:  "a volume becomes a bind mount only once the files are merged",
			files: map[string]string{"c.yml": "services:\n  a:\n    image: alpine\n    network_mode: none\n    volumes: ['d:/d']\nvolumes:\n  d:\n    driver: other\n    driver_opts: {device: /}\n", "o.yml": "volumes:\n  d:\n    driver: local\n"},
			stack: []string{"c.yml", "o.yml"},
			err:   "bind-mount disabled",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tc.files {
				require.NoError(t, os.MkdirAll(path.Dir(dir+"/"+name), 0o700))
				require.NoError(t, os.WriteFile(dir+"/"+name, []byte(content), 0o600))
			}

			err := validate(t, dir, tc.swarm, tc.stack, tc.env)
			require.ErrorContains(t, err, tc.err)
		})
	}
}

func TestValidationAcceptsWhatDeploys(t *testing.T) {
	for _, tc := range []struct {
		name  string
		swarm bool
		files map[string]string
		stack []string
	}{
		{
			name:  "extends a file above the entry point, inside the project",
			files: map[string]string{"sub/c.yml": "services:\n  a:\n    extends: {file: ../base.yml, service: s}\n    network_mode: none\n", "base.yml": "services:\n  s:\n    image: alpine\n"},
			stack: []string{"sub/c.yml"},
		},
		{
			name:  "an override file without an image",
			files: map[string]string{"c.yml": "services:\n  a:\n    image: alpine\n    network_mode: none\n", "o.yml": "services:\n  a:\n    labels: {x: y}\n"},
			stack: []string{"c.yml", "o.yml"},
		},
		{
			name:  "extends through a variable with a default",
			files: map[string]string{"c.yml": "services:\n  a:\n    extends: {file: '${BASE:-base.yml}', service: s}\n    network_mode: none\n", "base.yml": "services:\n  s:\n    image: alpine\n"},
			stack: []string{"c.yml"},
		},
		{
			name:  "reset and override tags",
			files: map[string]string{"c.yml": "services:\n  a:\n    image: alpine\n    network_mode: none\n    ports: ['80:80']\n", "o.yml": "services:\n  a:\n    ports: !reset []\n    labels: !override {x: y}\n"},
			stack: []string{"c.yml", "o.yml"},
		},
		{
			name:  "swarm override file without an image",
			swarm: true,
			files: map[string]string{"c.yml": "services:\n  a:\n    image: alpine\n    network_mode: none\n", "o.yml": "services:\n  a:\n    labels: {x: y}\n"},
			stack: []string{"c.yml", "o.yml"},
		},
		{
			name:  "swarm leaves a numeric field empty when only .env sets it",
			swarm: true,
			files: map[string]string{"c.yml": "version: '3.8'\nservices:\n  a:\n    image: alpine\n    network_mode: none\n    deploy:\n      resources:\n        limits:\n          cpus: '${C}'\n", ".env": "C=1\n"},
			stack: []string{"c.yml"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tc.files {
				require.NoError(t, os.MkdirAll(path.Dir(dir+"/"+name), 0o700))
				require.NoError(t, os.WriteFile(dir+"/"+name, []byte(content), 0o600))
			}

			err := validate(t, dir, tc.swarm, tc.stack, nil)
			// Only the network check needs Docker, which the test does not have.
			if err != nil {
				require.ErrorContains(t, err, "network access")
			}
		})
	}
}

func validate(t *testing.T, dir string, swarm bool, files []string, env []portainer.Pair) error {
	t.Helper()
	fileService, err := filesystem.NewService(t.TempDir(), "")
	require.NoError(t, err)

	stack := &portainer.Stack{Type: portainer.DockerComposeStack, Name: "app", ProjectPath: dir, EntryPoint: files[0], AdditionalFiles: files[1:], Env: env}
	if swarm {
		stack.Type = portainer.DockerSwarmStack
	}

	return stackutils.ValidateStackFiles(t.Context(), stack, &portainer.EndpointSecuritySettings{}, fileService, nil, nil)
}

// A user who may bind mount is still refused privileged mode, which the env file
// written at deployment could otherwise bring in.
func TestValidationGuardsIncludedEnvFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(dir+"/stack.env", []byte("services: {}\n"), 0o600))
	require.NoError(t, os.WriteFile(dir+"/c.yml", []byte("include: [stack.env]\nservices:\n  a:\n    image: alpine\n    network_mode: none\n"), 0o600))

	fileService, err := filesystem.NewService(t.TempDir(), "")
	require.NoError(t, err)
	settings := &portainer.EndpointSecuritySettings{AllowBindMountsForRegularUsers: true}
	stack := &portainer.Stack{Type: portainer.DockerComposeStack, Name: "app", ProjectPath: dir, EntryPoint: "c.yml"}
	validate := func() error {
		return stackutils.ValidateStackFiles(t.Context(), stack, settings, fileService, nil, nil)
	}

	// Without stack variables the file stays as it was validated.
	require.NoError(t, validate())

	stack.Env = []portainer.Pair{{Name: "A", Value: "b"}}
	require.ErrorContains(t, validate(), "include cannot be combined with stack variables")

	// Nothing is protected from a user who is allowed everything.
	settings = &portainer.EndpointSecuritySettings{
		AllowBindMountsForRegularUsers: true, AllowPrivilegedModeForRegularUsers: true, AllowHostNamespaceForRegularUsers: true,
		AllowDeviceMappingForRegularUsers: true, AllowSysctlSettingForRegularUsers: true, AllowSecurityOptForRegularUsers: true,
		AllowContainerCapabilitiesForRegularUsers: true,
	}
	require.NoError(t, validate())
}
