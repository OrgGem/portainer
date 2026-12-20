package gitops

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/filesystem"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/gitops/credentials"
	"github.com/portainer/portainer/api/http/security"
	"github.com/stretchr/testify/require"
)

type previewGit struct {
	portainer.GitService
	url, username, password string
	skipTLS                 bool
}

func (g *previewGit) CloneRepository(_ context.Context, dir, url, _, username, password string, skipTLS bool) error {
	g.url, g.username, g.password, g.skipTLS = url, username, password, skipTLS
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(filesystem.JoinPaths(dir, "stack.yml"), []byte("services: {}"), 0600)
}

func TestGitPreviewUsesOnlyBoundConnection(t *testing.T) {
	t.Parallel()
	_, db := datastore.MustNewTestStore(t, false, false)
	fs, err := filesystem.NewService(t.TempDir(), "")
	require.NoError(t, err)
	cred := &credentials.Credential{Name: "GitHub", ServerURL: "https://github.com", Provider: "github", Username: "bot"}
	require.NoError(t, db.Connection().UpdateTx(func(tx portainer.Transaction) error {
		return credentials.New(db.Connection()).Save(tx, cred, "test-token")
	}))
	for _, linked := range []bool{true, false} {
		src := &portainer.Source{Name: fmt.Sprintf("repo-%t", linked), Type: portainer.SourceTypeGit, Git: &gittypes.GitSource{URL: fmt.Sprintf("https://github.com/team/repo-%t", linked)}}
		if linked {
			src.Git.Authentication = &gittypes.GitAuthentication{GitCredentialID: cred.ID}
		}
		require.NoError(t, db.Source().Create(source.InsecureNewAdminContext(), src))
		git := &previewGit{}
		h := &Handler{dataStore: db, gitService: git, fileService: fs}
		body := fmt.Sprintf(`{"sourceID":%d,"repository":"https://other.example.com/path","targetFile":"stack.yml","username":"other","password":"inline","tlsSkipVerify":true}`, src.ID)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req = req.WithContext(security.StoreRestrictedRequestContext(req, &security.RestrictedRequestContext{
			IsAdmin: true, UserID: 1, User: &portainer.User{ID: 1, Role: portainer.AdministratorRole},
		}))
		rr := httptest.NewRecorder()
		require.Nil(t, h.gitOperationRepoFilePreview(rr, req))
		require.Contains(t, rr.Body.String(), "services: {}")
		require.NotContains(t, rr.Body.String(), "test-token")
		require.Equal(t, src.Git.URL, git.url)
		require.False(t, git.skipTLS)
		if linked {
			require.Equal(t, "bot", git.username)
			require.Equal(t, "test-token", git.password)
		} else {
			require.Empty(t, git.username)
			require.Empty(t, git.password)
		}
	}
}
