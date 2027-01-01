package deployments

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/git"
	"github.com/portainer/portainer/pkg/libstack"
	"github.com/portainer/portainer/pkg/libstack/compose"

	"github.com/stretchr/testify/require"
)

// Requires a local Docker daemon sharing t.TempDir() and a cached alpine:3.20.
// PORTAINER_TEST_CHECKOUT_DOCKER=1 go test -count=1 -run '^TestCheckoutDocker$' ./api/stacks/deployments
func TestCheckoutDocker(t *testing.T) {
	if os.Getenv("PORTAINER_TEST_CHECKOUT_DOCKER") != "1" {
		t.Skip("set PORTAINER_TEST_CHECKOUT_DOCKER=1 to run with local Docker")
	}
	for _, tc := range []struct {
		name             string
		rollback, orphan bool
	}{
		{"retry after rollback", true, false},
		{"remove service without pruning", false, true},
		{"remove service after rollback without pruning", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testCheckoutDocker(t, tc.rollback, tc.orphan)
		})
	}
}

func testCheckoutDocker(t *testing.T, rollback, orphan bool) {
	root := t.TempDir()
	dir := filepath.Join(root, "1")
	project := "checkout-" + strings.ToLower(rand.Text())
	docker := func(args ...string) string {
		t.Helper()
		// Cleanup also runs after t.Context() is cancelled.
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
		return docker("ps", "-aq", "--no-trunc", "--filter", "label=com.docker.compose.project="+project)
	}
	require.Empty(t, containers())
	var cache string
	t.Cleanup(func() {
		if ids := strings.Fields(containers()); len(ids) > 0 {
			docker(append([]string{"rm", "-fv"}, ids...)...)
		}
		// Compose reuses the anonymous volume by name on recreation, so
		// docker rm -v may leave it behind.
		if cache != "" {
			docker("volume", "rm", "--force", cache)
		}
	})
	docker("image", "inspect", "--format={{.Id}}", "alpine:3.20")

	writeCheckout := func(path, rev string, includeApp bool) {
		yaml := `services:
  static:
    image: alpine:3.20
    pull_policy: never
    network_mode: none
    command: ["sleep", "360"]
    stop_grace_period: 1s
`
		if includeApp {
			yaml += `  app:
    image: alpine:3.20
    pull_policy: never
    network_mode: none
    command: ["sleep", "360"]
    stop_grace_period: 1s
    volumes: ["./data:/data", "/cache"]
`
		}
		// The tracked file forces a directory merge instead of a whole-directory rename.
		writeTree(t, path, map[string]string{"compose.yaml": yaml, "data/.gitkeep": rev})
	}

	endpoint := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: os.Getenv("DOCKER_HOST")}
	if endpoint.URL == "" {
		endpoint.URL = "unix:///var/run/docker.sock"
	}
	factory := dockerclient.NewClientFactory(nil, nil)
	deployer := compose.NewComposeDeployer()
	deploy := func(folder *libstack.ReplacedFolder, prune bool) error {
		ctx := t.Context()
		if folder != nil {
			ctx = libstack.WithReplacedFolder(ctx, folder)
		}
		return deployer.Deploy(ctx, []string{filepath.Join(dir, "compose.yaml")}, libstack.DeployOptions{
			Options:           libstack.Options{ProjectName: project, WorkingDir: dir},
			SkipRuntimePolicy: true,
			RemoveOrphans:     prune,
		})
	}
	writeCheckout(dir, "old", true)
	require.NoError(t, deploy(nil, false))
	id := func(service string) string {
		return docker("inspect", "--format={{.Id}}", project+"-"+service+"-1")
	}
	app, static := id("app"), id("static")
	cache = docker("inspect", `--format={{range .Mounts}}{{if eq .Destination "/cache"}}{{.Name}}{{end}}{{end}}`, app)
	require.NotEmpty(t, cache)
	docker("exec", app, "sh", "-c", "echo cache-ok > /cache/test; echo first > /data/first")

	currentRev := "old"
	install := func(rev string, includeApp, prune bool, readinessErr error) {
		t.Helper()
		stage := filepath.Join(root, ".automatic-"+rev)
		checkout := filepath.Join(stage, "checkout")
		writeCheckout(checkout, rev, includeApp)
		state := NewCheckout(t.Context(), factory, endpoint, "", dir)
		files := git.CheckoutFiles{Previous: deletedByGit(map[string]string{"data/.gitkeep": currentRev})}
		err := installAutomatic(state, checkout, files, func() error {
			if err := deploy(state.Folder, prune); err != nil {
				return err
			}
			return readinessErr
		})
		require.ErrorIs(t, err, readinessErr)
		if readinessErr != nil || (!includeApp && !prune) {
			require.Contains(t, state.Note(), dir)
		}
		if readinessErr == nil {
			currentRev = rev
		}
		require.NoError(t, os.RemoveAll(stage))
		require.Equal(t, static, id("static"))
		if includeApp {
			require.NotEqual(t, app, id("app"))
			app = id("app")
			require.Equal(t, rev, docker("exec", app, "cat", "/data/.gitkeep"))
			require.Equal(t, "first", docker("exec", app, "cat", "/data/first"))
		} else if prune {
			require.Empty(t, docker("ps", "-aq", "--filter", "id="+app))
		} else {
			require.Equal(t, app, id("app"))
		}
	}

	mountedRev := "old"
	if rollback {
		install("bad", true, !orphan, errors.New("readiness failed after Compose Up"))
		requireFile(t, dir, "data/.gitkeep", "old")
		require.Equal(t, "cache-ok", docker("exec", app, "cat", "/cache/test"))
		mountedRev = "bad"
	}
	docker("exec", app, "sh", "-c", "echo late > /data/upload")
	install("next", !orphan, !orphan, nil)
	require.Equal(t, "cache-ok", docker("exec", app, "cat", "/cache/test"))
	require.Equal(t, "late", docker("exec", app, "cat", "/data/upload"))
	if orphan {
		require.Equal(t, mountedRev, docker("exec", app, "cat", "/data/.gitkeep"))
		docker("exec", app, "sh", "-c", "echo retained > /data/another")
		install("again", false, false, nil)
		require.Equal(t, "retained", docker("exec", app, "cat", "/data/another"))
		docker("stop", "--time=1", app)
		install("stopped", false, false, nil)
		require.Equal(t, "exited", docker("inspect", "--format={{.State.Status}}", app))
		held := dir + ".previous-.automatic-next"
		if rollback {
			held = dir + ".failed-.automatic-bad"
		}
		requireFile(t, held, "data/.gitkeep", mountedRev)
		requireFile(t, held, "data/another", "retained\n")
		install("prune", false, true, nil)
		requireFile(t, dir, "data/another", "retained\n")
	}
	requireFile(t, dir, "data/first", "first\n")
	requireFile(t, dir, "data/upload", "late\n")
	kept, err := filepath.Glob(dir + ".failed-*")
	require.NoError(t, err)
	require.Empty(t, kept, "no container remains on the failed checkout")
	previous, err := filepath.Glob(dir + ".previous-*")
	require.NoError(t, err)
	require.Empty(t, previous, "no container remains on any prior checkout")
}
