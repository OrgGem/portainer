package stacks

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/filesystem"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/pkg/libstack"
	"github.com/portainer/portainer/pkg/libstack/compose"

	"github.com/stretchr/testify/require"
)

type reviewedDockerDeployer struct{ stubStackDeployer }

func (*reviewedDockerDeployer) DeployComposeStack(ctx context.Context, stack *portainer.Stack, _ *portainer.Endpoint, _ []portainer.Registry, prune, _, _ bool) error {
	// Stand in for a builder that started the cached image without reporting
	// its ID. The handler's waitReviewed rejects this immediately after real Up.
	if review := libstack.BuildReviewFromContext(ctx); review != nil && len(review.Sources) != 0 {
		ctx = libstack.WithBuildReview(ctx, &libstack.BuildReview{})
	}
	file := filesystem.JoinPaths(stack.ProjectPath, stack.EntryPoint)
	return compose.NewComposeDeployer().Deploy(ctx, []string{file}, libstack.DeployOptions{
		Options:           libstack.Options{ProjectName: stack.Name, WorkingDir: stack.ProjectPath},
		RemoveOrphans:     prune,
		SkipRuntimePolicy: true,
	})
}

// Requires a local Docker daemon sharing t.TempDir() and cached alpine:3.20.
func TestDeployReviewedDocker(t *testing.T) {
	if os.Getenv("PORTAINER_TEST_CHECKOUT_DOCKER") != "1" {
		t.Skip("set PORTAINER_TEST_CHECKOUT_DOCKER=1 to run with local Docker")
	}
	root := t.TempDir()
	h, db, stack, sourceID, ep := setupGitStackUpdateTest(t, &mockStackGitService{})
	ep.URL = os.Getenv("DOCKER_HOST")
	if ep.URL == "" {
		ep.URL = "unix:///var/run/docker.sock"
	}
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	files, err := filesystem.NewService(root, "files")
	require.NoError(t, err)
	h.FileService = files
	h.DockerClientFactory = dockerclient.NewClientFactory(nil, nil)
	h.StackDeployer = &reviewedDockerDeployer{}
	stack.Name = "approval-" + strings.ToLower(rand.Text())
	stack.ProjectPath = filesystem.JoinPaths(root, "project")
	stack.EntryPoint, stack.AdditionalFiles = "compose.yaml", nil
	stack.Option.Prune = false
	require.NoError(t, os.MkdirAll(stack.ProjectPath, 0o700))
	require.NoError(t, db.Stack().Update(stack.ID, stack))
	target := &reviewTarget{
		stack: stack, endpoint: ep, sourceID: sourceID,
		cfg:  &gittypes.RepoConfig{URL: "https://gitlab.internal/org/app-repo.git", ReferenceName: "refs/heads/production"},
		user: &security.RestrictedRequestContext{UserID: 1, IsAdmin: true},
	}

	docker := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var stderr strings.Builder
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		require.NoError(t, err, "docker %v: %s", args, stderr.String())
		return strings.TrimSpace(string(out))
	}
	containers := func() string {
		return docker("ps", "-aq", "--no-trunc", "--filter", "label=com.docker.compose.project="+stack.Name)
	}
	require.Empty(t, containers())
	t.Cleanup(func() {
		if ids := strings.Fields(containers()); len(ids) > 0 {
			docker(append([]string{"rm", "-fv"}, ids...)...)
		}
	})
	docker("image", "inspect", "--format={{.Id}}", "alpine:3.20")

	approve := func(rev string, app runs.ServiceChange) {
		t.Helper()
		yaml := `services:
  static: &base
    image: alpine:3.20
    pull_policy: never
    network_mode: none
    command: ["sleep", "360"]
    stop_grace_period: 1s
`
		if app.Action != "removed" {
			yaml += `  app:
    <<: *base
    volumes: ["./data:/data"]
`
		}
		stage := filesystem.JoinPaths(root, ".approval-"+rev)
		checkout := filesystem.JoinPaths(stage, "checkout")
		require.NoError(t, os.MkdirAll(filesystem.JoinPaths(checkout, "data"), 0o700))
		require.NoError(t, os.WriteFile(filesystem.JoinPaths(checkout, "data", ".gitkeep"), []byte(rev), 0o600))
		require.NoError(t, os.WriteFile(filesystem.JoinPaths(checkout, stack.EntryPoint), []byte(yaml), 0o600))
		event := runs.New("approve", "admin")
		event.Commit = rev
		w := httptest.NewRecorder()
		httpErr := h.deployReviewed(w, target, event, checkout, []runs.ServiceChange{
			{Name: "static", After: "alpine:3.20"}, app,
		})
		require.NoError(t, os.RemoveAll(stage))
		if app.Build != nil {
			require.NotNil(t, httpErr)
			require.Contains(t, httpErr.Message, "Unable to verify the built image")
			return
		}
		require.Nil(t, httpErr)
		require.Equal(t, http.StatusNoContent, w.Code)
	}

	appID := func() string { return docker("inspect", "--format={{.Id}}", stack.Name+"-app-1") }
	approve("old", runs.ServiceChange{Name: "app", After: "alpine:3.20"})
	old := appID()
	approve("failed", runs.ServiceChange{Name: "app", Build: &libstack.BuildSource{Context: ".", Dockerfile: "Dockerfile"}})
	app := appID()
	require.NotEqual(t, old, app)
	marker, err := os.ReadFile(filesystem.JoinPaths(stack.ProjectPath, "data", ".gitkeep"))
	require.NoError(t, err)
	require.Equal(t, "old", string(marker))
	require.Equal(t, "failed", docker("exec", app, "cat", "/data/.gitkeep"))
	docker("exec", app, "sh", "-c", "echo late > /data/upload")

	approve("removed", runs.ServiceChange{Name: "app", Action: "removed"})
	require.Equal(t, app, appID())
	require.Equal(t, "failed", docker("exec", app, "cat", "/data/.gitkeep"))
	require.Equal(t, "late", docker("exec", app, "cat", "/data/upload"))
	docker("exec", app, "sh", "-c", "echo retained > /data/another")
	require.Equal(t, "retained", docker("exec", app, "cat", "/data/another"))
}
