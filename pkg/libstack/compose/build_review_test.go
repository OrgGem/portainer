package compose

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/cli/cli/command"
	"github.com/docker/compose/v2/pkg/api"
	composeapi "github.com/docker/compose/v2/pkg/compose"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/libstack"
	"github.com/stretchr/testify/require"
)

type reviewCompose struct {
	recordingComposeBuild
	pull    api.PullOptions
	started types.Services
}

func (c *reviewCompose) Pull(_ context.Context, _ *types.Project, opts api.PullOptions) error {
	c.pull = opts
	return nil
}

func (c *reviewCompose) Up(_ context.Context, project *types.Project, _ api.UpOptions) error {
	c.started = project.Services
	return nil
}

func TestReviewedMixedStackPullAndBuild(t *testing.T) {
	root := t.TempDir()
	files := []string{createFile(t, root, "compose.yaml", `services:
  app:
    build: .
    image: team/app:dev
  cache:
    image: redis:alpine
`)}
	server, images := newFakeDockerImageServer(t)
	service := &reviewCompose{}
	d := NewComposeDeployer()
	d.createComposeServiceFn = func(command.Cli, ...composeapi.Option) api.Compose { return service }
	d.GetBuildPolicy = func() (portainer.ComposeBuildPolicy, error) {
		return portainer.ComposeBuildPolicy{UseLegacyBuild: true}, nil
	}
	opts := libstack.Options{ProjectName: "review", WorkingDir: root, Host: "tcp://" + strings.TrimPrefix(server.URL, "http://")}
	review := &libstack.BuildReview{Sources: map[string]libstack.BuildSource{"app": {Context: ".", Dockerfile: "Dockerfile"}}}
	ctx := libstack.WithBuildReview(t.Context(), review)
	require.NoError(t, d.Pull(ctx, files, opts))
	require.True(t, service.pull.IgnoreBuildable)
	require.NoError(t, d.Deploy(ctx, files, libstack.DeployOptions{Options: opts}))
	require.True(t, service.called)
	require.NotEmpty(t, review.ImageIDs["app"])
	require.Equal(t, images.imageIDs[service.buildImage], review.ImageIDs["app"])
	require.Equal(t, review.ImageIDs["app"], service.started["app"].Image)
	require.Equal(t, "redis:alpine", service.started["cache"].Image)
	require.NotContains(t, review.ImageIDs, "cache")
	require.NoError(t, d.Pull(t.Context(), files, opts))
	require.False(t, service.pull.IgnoreBuildable)
}

func TestReviewedBuildsMatchResolvedProject(t *testing.T) {
	root := t.TempDir()
	composeFile := createFile(t, root, "compose.yaml", `services:
  app:
    build: .
  worker:
    build:
      context: ./src
      dockerfile: ../docker/Worker
    image: team/worker:v1
  redis:
    image: redis:alpine
`)
	project, err := createProject(t.Context(), []string{composeFile}, libstack.Options{ProjectName: "approved"})
	require.NoError(t, err)
	review := &libstack.BuildReview{Sources: map[string]libstack.BuildSource{
		"app":    {Context: ".", Dockerfile: "Dockerfile"},
		"worker": {Context: "src", Dockerfile: "docker/Worker"},
	}}
	require.NoError(t, validateReviewedBuilds(project, root, review))
	b := project.Services["worker"].Build
	b.Context = filepath.Join(root, "other")
	require.Error(t, validateReviewedBuilds(project, root, review))
	b.Context = filepath.Join(root, "src")
	b.Dockerfile = "other"
	require.Error(t, validateReviewedBuilds(project, root, review))
	b.Dockerfile = "../docker/Worker"
	b.DockerfileInline = "FROM scratch"
	require.Error(t, validateReviewedBuilds(project, root, review))
	b.DockerfileInline = ""
	delete(review.Sources, "worker")
	require.Error(t, validateReviewedBuilds(project, root, review))
	delete(project.Services, "app")
	delete(project.Services, "worker")
	require.Error(t, validateReviewedBuilds(project, root, review))
	require.NoError(t, validateReviewedBuilds(project, root, nil))
}

// Mandatory Test #8: Reviewed Dockerfile build succeeds with relative --data path on both Local and Agent.
func TestReviewedRelativeDataPathLocalAndAgent(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)

	relWorkingDir := filepath.Join(".", "data", "compose", "1")
	require.NoError(t, os.MkdirAll(filepath.Join(relWorkingDir, "src"), 0700))
	require.NoError(t, os.MkdirAll(filepath.Join(relWorkingDir, "docker"), 0700))
	composeFile := createFile(t, relWorkingDir, "compose.yaml", `services:
  app:
    build:
      context: ./src
      dockerfile: ../docker/App.Dockerfile
    image: team/app:rel
`)
	createFile(t, filepath.Join(relWorkingDir, "docker"), "App.Dockerfile", "FROM scratch\n")

	runCase := func(t *testing.T, host string, images *fakeDockerImages) {
		t.Helper()
		service := &reviewCompose{}
		d := NewComposeDeployer()
		d.createComposeServiceFn = func(command.Cli, ...composeapi.Option) api.Compose { return service }
		d.GetBuildPolicy = func() (portainer.ComposeBuildPolicy, error) {
			return portainer.ComposeBuildPolicy{UseLegacyBuild: true}, nil
		}
		opts := libstack.Options{
			ProjectName: "rel-review",
			WorkingDir:  relWorkingDir,
			Host:        host,
		}
		review := &libstack.BuildReview{
			Sources: map[string]libstack.BuildSource{
				"app": {Context: "src", Dockerfile: "docker/App.Dockerfile"},
			},
		}
		ctx := libstack.WithBuildReview(t.Context(), review)
		require.NoError(t, d.Pull(ctx, []string{composeFile}, opts))
		require.True(t, service.pull.IgnoreBuildable)
		require.NoError(t, d.Deploy(ctx, []string{composeFile}, libstack.DeployOptions{Options: opts}))
		require.True(t, service.called)
		require.NotEmpty(t, review.ImageIDs["app"])
		require.Equal(t, images.imageIDs[service.buildImage], review.ImageIDs["app"])
		require.Equal(t, review.ImageIDs["app"], service.started["app"].Image)

		// Mismatched Dockerfile must still be rejected even with relative WorkingDir.
		badReview := &libstack.BuildReview{
			Sources: map[string]libstack.BuildSource{
				"app": {Context: "src", Dockerfile: "src/Dockerfile"},
			},
		}
		require.Error(t, d.Deploy(libstack.WithBuildReview(t.Context(), badReview), []string{composeFile}, libstack.DeployOptions{Options: opts}))
	}

	t.Run("AgentTCP", func(t *testing.T) {
		server, images := newFakeDockerImageServer(t)
		runCase(t, "tcp://"+strings.TrimPrefix(server.URL, "http://"), images)
	})

	t.Run("LocalUnix", func(t *testing.T) {
		tcpServer, images := newFakeDockerImageServer(t)
		sock := filepath.Join(t.TempDir(), "docker.sock")
		ln, err := net.Listen("unix", sock)
		require.NoError(t, err)
		unixSrv := &http.Server{Handler: tcpServer.Config.Handler}
		go func() { _ = unixSrv.Serve(ln) }()
		t.Cleanup(func() { _ = unixSrv.Close() })
		runCase(t, "unix://"+sock, images)
	})
}
