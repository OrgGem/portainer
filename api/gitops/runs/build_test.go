package runs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/libstack"
	"github.com/stretchr/testify/require"
)

func TestReviewBuildsFromCheckout(t *testing.T) {
	old, next := t.TempDir(), t.TempDir()
	s := &portainer.Stack{ProjectPath: old, EntryPoint: "deploy/compose.yaml", GitWatchPaths: []string{"deploy"}}
	for _, dir := range []string{old, next} {
		for name, data := range map[string]string{
			s.EntryPoint: `services:
  api:
    build: ../api
  worker:
    image: team/worker:review
    build:
      context: ..
      dockerfile: deploy/Worker.Dockerfile
      target: final
      args:
        MODE: private-build-arg
  cache:
    image: redis:alpine
`,
			"api/Dockerfile":           "FROM alpine\nCOPY main /main\n",
			"deploy/Worker.Dockerfile": "FROM alpine AS final\n",
			"api/main":                 "old",
		} {
			f := filepath.Join(dir, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(f), 0700))
			require.NoError(t, os.WriteFile(f, []byte(data), 0600))
		}
	}
	require.NoError(t, os.WriteFile(filepath.Join(next, "api/main"), []byte("new"), 0600))
	p, err := Compare(s, next, "new")
	require.NoError(t, err)
	require.Empty(t, p.Blocked)
	require.Equal(t, []Change{{"api/main", "modified"}}, p.Files)
	require.Equal(t, &libstack.BuildSource{Context: "api", Dockerfile: "api/Dockerfile"}, p.Services[0].Build)
	require.Empty(t, p.Services[0].After)
	require.Nil(t, p.Services[1].Build)
	require.Equal(t, "redis:alpine", p.Services[1].After)
	require.Equal(t, &libstack.BuildSource{Context: ".", Dockerfile: "deploy/Worker.Dockerfile"}, p.Services[2].Build)
	require.Equal(t, "team/worker:review", p.Services[2].After)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "private-build-arg")
	s.GitReviewPolicy = &portainer.GitReviewPolicy{PublicKey: "configured"}
	p, err = Compare(s, next, "new")
	require.NoError(t, err)
	require.Contains(t, p.Blocked, "Signed CI")
	// A locally built output tag cannot replace a signed CI artifact.
	require.Nil(t, signedPayload(BuildInfo{}, "workflow", p.Services[2:]))
}

func TestReviewBuildSourceValidation(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "Dockerfile"), []byte("FROM scratch\n"), 0600))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "github.com", "org", "repo"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "github.com", "org", "repo", "Dockerfile"), []byte("FROM scratch\n"), 0600))
	for _, raw := range []any{".", "./", map[string]any{}, map[string]any{"dockerfile": "Dockerfile"}} {
		require.Equal(t, &libstack.BuildSource{Context: ".", Dockerfile: "Dockerfile"}, buildSource(root, "compose.yml", raw))
	}
	for _, raw := range []any{"", "/tmp", "..", "https://example.org/context", "github.com/org/repo", "git@github.com/org/repo", "$CONTEXT", "missing", "Dockerfile", true,
		map[string]any{"context": false}, map[string]any{"dockerfile": "../Dockerfile"}, map[string]any{"dockerfile": "/Dockerfile"},
		map[string]any{"dockerfile": "missing"}, map[string]any{"dockerfile": "."}, map[string]any{"dockerfile_inline": "FROM scratch"},
		map[string]any{"additional_contexts": map[string]any{"src": ".."}}, map[string]any{"ssh": []string{"default"}},
	} {
		require.Nil(t, buildSource(root, "compose.yml", raw), "%v", raw)
	}
	for _, image := range []string{"bad image", "demo@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		var p Preview
		p.inspect(composeFile{}, composeFile{Services: map[string]map[string]any{"app": {"build": ".", "image": image}}}, root, "compose.yml")
		require.NotEmpty(t, p.Blocked)
	}
}
