package deployments

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/stretchr/testify/require"
)

type autoGitStub struct {
	portainer.GitService
	calls         int
	afterCheckout func()
	content       string
}

func (g *autoGitStub) LatestCommitID(context.Context, string, string, string, string, bool) (string, error) {
	g.calls++
	return "revision-2", nil
}

func (g *autoGitStub) CloneRepository(_ context.Context, dir, _, _, _, _ string, _ bool) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if g.afterCheckout != nil {
		g.afterCheckout()
	}
	return os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(g.content), 0600)
}

type automaticCompose struct {
	portainer.ComposeStackManager
	pulls, ups  int
	afterPull   func()
	fail, prune bool
}

func (c *automaticCompose) Pull(context.Context, *portainer.Stack, *portainer.Endpoint, portainer.ComposeOptions) error {
	c.pulls++
	if c.afterPull != nil {
		c.afterPull()
	}
	return nil
}

func (c *automaticCompose) Up(_ context.Context, _ *portainer.Stack, _ *portainer.Endpoint, options portainer.ComposeUpOptions) error {
	c.prune = options.Prune
	c.ups++
	if c.fail {
		return errors.New("deployment failed")
	}
	return nil
}

func TestManualIgnoresSharedSourceAndWebhook(t *testing.T) {
	db, s, _ := setupDeploymentIdentity(t, portainer.DockerEnvironment)
	s.DeploymentMode, s.DeploymentIdentity = runs.Manual, nil
	require.NoError(t, db.Stack().Update(s.ID, s))
	g := &autoGitStub{}
	require.NoError(t, RedeployWhenChanged(t.Context(), s.ID, nil, db, g, nil))
	require.NoError(t, RedeployFromWebhook(t.Context(), s.ID, nil, db, g, nil, GitPush{WebhookID: "test"}))
	require.Zero(t, g.calls)
	j, err := runs.Read(db, s)
	require.NoError(t, err)
	require.Equal(t, "Manual deployment mode", j.Events[0].Reason)
	for _, mode := range []string{runs.Automatic, runs.Approval, "unknown", ""} {
		s.DeploymentMode = mode
		require.NoError(t, db.Stack().Update(s.ID, s))
		require.ErrorIs(t, RedeployWhenChanged(t.Context(), s.ID, nil, db, g, nil), security.ErrStackDockerAccessDenied)
	}
	require.Zero(t, g.calls)
}

func TestScopedAutomatic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local Docker Unix socket")
	}
	for _, tc := range []string{"success", "prune", "host", "checkout", "pull", "compose", "unsafe", "disabled", "pending"} {
		t.Run(tc, func(t *testing.T) {
			db, s, bot := setupDeploymentIdentity(t, portainer.DockerEnvironment)
			sock := filepath.Join(t.TempDir(), "docker.sock")
			listener, err := net.Listen("unix", sock)
			require.NoError(t, err)
			daemon := "identity-daemon"
			if tc == "host" {
				daemon = "replaced"
			}
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Api-Version", "1.45")
				switch {
				case strings.HasSuffix(r.URL.Path, "/_ping"):
					fmt.Fprint(w, "OK")
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					fmt.Fprint(w, "[]")
				case strings.HasSuffix(r.URL.Path, "/info"):
					fmt.Fprintf(w, `{"ID":%q,"Swarm":{"LocalNodeState":"inactive"}}`, daemon)
				default:
					http.NotFound(w, r)
				}
			})}
			defer server.Close()
			go server.Serve(listener)
			ep, err := db.Endpoint().Endpoint(s.EndpointID)
			require.NoError(t, err)
			ep.URL = "unix://" + sock
			require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
			s.UpdatedBy = "deleted-former-editor"
			s.Option = &portainer.StackOption{Prune: tc == "prune"}
			s.DeploymentIdentity, err = BindDeploymentIdentity(db, s, bot.ID)
			require.NoError(t, err)
			if tc == "pending" {
				s.Configuration = &portainer.StackConfiguration{PendingRevision: "pending"}
			}
			require.NoError(t, db.Stack().Update(s.ID, s))
			if tc == "disabled" {
				wf, err := db.Workflow().Read(s.WorkflowID)
				require.NoError(t, err)
				src, err := db.Source().Read(adminUserContext, wf.Artifacts[0].Files[0].SourceID)
				require.NoError(t, err)
				src.Interval = ""
				require.NoError(t, db.Source().Update(adminUserContext, src.ID, src))
			}
			revoke := func() {
				m, err := db.TeamMembership().TeamMembershipsByUserID(bot.ID)
				require.NoError(t, err)
				require.NoError(t, db.TeamMembership().Delete(m[0].ID))
			}
			g := &autoGitStub{content: "services:\n  app:\n    image: alpine:3\n"}
			manager := &automaticCompose{fail: tc == "compose"}
			switch tc {
			case "checkout":
				g.afterCheckout = revoke
			case "pull":
				manager.afterPull = revoke
			case "unsafe":
				g.content += "    privileged: true\n"
			}
			deployer := NewStackDeployer(nil, manager, nil, dockerclient.NewClientFactory(nil, nil), db)
			fs, err := filesystem.NewService(t.TempDir(), "files")
			require.NoError(t, err)
			path := filepath.Join(s.ProjectPath, s.EntryPoint)
			require.NoError(t, os.WriteFile(path, []byte("original"), 0600))
			// Bind mount data that Git does not manage.
			data := filesystem.JoinPaths(s.ProjectPath, "data")
			require.NoError(t, os.WriteFile(data, []byte("rows"), 0600))
			deploy := func() error { return RedeployWhenChanged(t.Context(), s.ID, deployer, db, g, fs) }
			err = deploy()
			j, rerr := runs.Read(db, s)
			require.NoError(t, rerr)
			require.NotEmpty(t, j.Events)
			if tc == "pending" {
				require.Equal(t, "system", j.Events[0].Actor)
			} else {
				require.Equal(t, bot.Username, j.Events[0].Actor)
			}
			current, rerr := db.Stack().Read(s.ID)
			require.NoError(t, rerr)
			require.NotEqual(t, portainer.StackStatusDeploying, current.Status)
			b, rerr := os.ReadFile(path)
			require.NoError(t, rerr)
			kept, rerr := os.ReadFile(data)
			require.NoError(t, rerr)
			require.Equal(t, "rows", string(kept))
			if tc == "success" || tc == "prune" {
				require.NoError(t, err, j.Events[0].Reason)
				require.Equal(t, g.content, string(b))
				require.Equal(t, "revision-2", current.CurrentDeploymentInfo.ConfigHash)
				require.Equal(t, "success", j.Events[0].Status)
				require.NoError(t, deploy())
				require.Equal(t, 1, manager.pulls)
				require.Equal(t, 1, manager.ups)
				require.Equal(t, tc == "prune", manager.prune)
			} else {
				require.Error(t, err)
				require.Equal(t, "original", string(b))
				require.Nil(t, current.CurrentDeploymentInfo)
				if tc != "compose" {
					require.Zero(t, manager.ups)
					require.Equal(t, "blocked", j.Events[0].Status)
				}
				if tc == "pull" {
					require.Equal(t, 1, manager.pulls)
					require.Equal(t, portainer.StackStatusActive, current.Status)
					require.Equal(t, "blocked", j.LastAttempt.Status)
				}
				if tc == "disabled" || tc == "pending" {
					require.Zero(t, g.calls)
				}
			}
		})
	}
}
