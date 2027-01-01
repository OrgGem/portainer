package stacks

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"

	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/filesystem"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"

	"github.com/stretchr/testify/require"
)

func TestDeployReviewedKeepsLocalFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local Docker Unix socket")
	}
	for _, deployErr := range []error{nil, errors.New("up failed")} {
		t.Run(fmt.Sprint(deployErr), func(t *testing.T) {
			h, db, s, sourceID, ep := setupGitStackUpdateTest(t, &mockStackGitService{})
			sock := filesystem.JoinPaths(t.TempDir(), "docker.sock")
			listener, err := net.Listen("unix", sock)
			require.NoError(t, err)
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Api-Version", "1.45")
				if strings.HasSuffix(r.URL.Path, "/info") {
					_, _ = w.Write([]byte(`{"ID":"test-daemon"}`))
					return
				}
				if strings.HasSuffix(r.URL.Path, "/containers/json") {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte("[]"))
					return
				}
				_, _ = w.Write([]byte("OK"))
			})}
			defer func() { _ = server.Close() }()
			go func() { _ = server.Serve(listener) }()
			ep.URL = "unix://" + sock
			require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))

			h.FileService, err = filesystem.NewService(t.TempDir(), "files")
			require.NoError(t, err)
			h.StackDeployer = &stubStackDeployer{deployErr: deployErr}
			h.DockerClientFactory = dockerclient.NewClientFactory(nil, nil)

			root := t.TempDir()
			s.ProjectPath = filesystem.JoinPaths(root, "project")
			checkout := filesystem.JoinPaths(root, "checkout")
			require.NoError(t, os.MkdirAll(filesystem.JoinPaths(s.ProjectPath, "data"), 0o700))
			require.NoError(t, os.MkdirAll(checkout, 0o700))
			require.NoError(t, os.WriteFile(filesystem.JoinPaths(s.ProjectPath, "data", "db"), []byte("rows"), 0o600))
			require.NoError(t, db.Stack().Update(s.ID, s))

			target := &reviewTarget{stack: s, endpoint: ep, sourceID: sourceID, cfg: &gittypes.RepoConfig{URL: "https://gitlab.internal/org/app-repo.git", ReferenceName: "refs/heads/production"},
				user: &security.RestrictedRequestContext{UserID: 1, IsAdmin: true}}
			w := httptest.NewRecorder()
			httpErr := h.deployReviewed(w, target, runs.New("approve", "admin"), checkout, nil)
			require.Equal(t, deployErr == nil, httpErr == nil)

			got, err := os.ReadFile(filesystem.JoinPaths(s.ProjectPath, "data", "db"))
			require.NoError(t, err)
			require.Equal(t, "rows", string(got))
		})
	}
}
