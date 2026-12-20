package stacks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/git/update"
	"github.com/portainer/portainer/api/gitops/credentials"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/stretchr/testify/require"
)

type credentialGitService struct {
	mockStackGitService
	cloneUser, clonePass string
}

func (m *credentialGitService) CloneRepository(_ context.Context, _, _, _, username, password string, _ bool) error {
	m.cloneUser, m.clonePass = username, password
	return nil
}

func TestSavedGitCredentialStackLifecycle(t *testing.T) {
	t.Parallel()
	git := &credentialGitService{}
	handler, db, stack, id, endpoint := setupGitStackUpdateTest(t, git)
	admin := source.InsecureNewAdminContext()
	store := credentials.New(db.Connection())
	credential := &credentials.Credential{Name: "Deploy", Provider: "gitlab", ServerURL: "https://gitlab.internal", Username: "bot", Scopes: []string{"org"}}
	save := func(token string) {
		t.Helper()
		require.NoError(t, db.Connection().UpdateTx(func(tx portainer.Transaction) error {
			return store.Save(tx, credential, token)
		}))
	}
	save("initial-test-pat")
	src, err := db.Source().Read(admin, id)
	require.NoError(t, err)
	src.Git.TLSSkipVerify = false
	src.Git.Authentication = &gittypes.GitAuthentication{GitCredentialID: credential.ID}
	require.NoError(t, db.Source().Update(admin, id, src))

	// Stack settings may still change. Only an explicit source switch can
	// replace the connection, including for an administrator.
	for _, body := range []string{
		`{"RepositoryURL":"https://gitlab.internal/org/another"}`,
		`{"RepositoryURL":"https://other.example.com/org/app-repo"}`,
		`{"TLSSkipVerify":true}`,
		`{"RepositoryUsername":"another"}`,
		`{"RepositoryPassword":"replacement"}`,
		`{"ClearRepositoryAuthentication":true}`,
	} {
		rr := sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(body), "")
		require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	}
	require.Zero(t, git.callCount)
	rr := sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(`{"RepositoryReferenceName":"refs/heads/release","RepositoryUsername":"bot","RepositoryPassword":"[REDACTED]"}`), "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NotContains(t, rr.Body.String(), "initial-test-pat")

	load := func() *gittypes.RepoConfig {
		t.Helper()
		var cfg *gittypes.RepoConfig
		require.NoError(t, db.ViewTx(func(tx dataservices.DataStoreTx) error {
			var err error
			cfg, _, err = loadGitConfigForStack(tx, admin, stack.WorkflowID, stack.ID)
			return err
		}))
		require.NotNil(t, cfg)
		require.Equal(t, "refs/heads/release", cfg.ReferenceName)
		require.Equal(t, credential.ID, cfg.Authentication.GitCredentialID)
		require.Equal(t, credential.Version, cfg.Authentication.GitCredentialVersion)
		require.Empty(t, cfg.Authentication.Password)
		return cfg
	}
	old := load()
	_, err = stackutils.DownloadGitRepository(t.Context(), *old, git, t.TempDir)
	require.NoError(t, err)
	require.Equal(t, "bot", git.cloneUser)
	require.Equal(t, "initial-test-pat", git.clonePass)
	require.Equal(t, git.clonePass, git.lastPass)
	require.Empty(t, old.Authentication.Password)
	before, err := runs.Fingerprint(stack, old, id)
	require.NoError(t, err)

	write := func(cfg *gittypes.RepoConfig) error {
		return db.UpdateTx(func(tx dataservices.DataStoreTx) error {
			return saveStackGitConfig(tx, admin, stack.WorkflowID, stack.ID, id, 0, cfg)
		})
	}
	require.NoError(t, write(old))
	save("rotated-test-pat")
	require.Error(t, write(old), "a stale deployment cannot change the live source")
	current := load()
	after, err := runs.Fingerprint(stack, current, id)
	require.NoError(t, err)
	require.NotEqual(t, before, after, "rotation invalidates pending approval")

	updated, _, err := update.UpdateGitObject(t.Context(), git, "stack", current, false, t.TempDir())
	require.NoError(t, err)
	require.True(t, updated)
	require.Equal(t, "rotated-test-pat", git.lastPass)
	require.Equal(t, "rotated-test-pat", git.clonePass)
	data, err := json.Marshal(current)
	require.NoError(t, err)
	require.NotContains(t, string(data), "rotated-test-pat")
	// Serialized metadata is insufficient to operate Git independently.
	var detached gittypes.RepoConfig
	require.NoError(t, json.Unmarshal(data, &detached))
	_, _, err = update.UpdateGitObject(t.Context(), git, "stack", &detached, false, t.TempDir())
	require.Error(t, err)
	_, err = stackutils.DownloadGitRepository(t.Context(), detached, git, t.TempDir)
	require.Error(t, err)
	require.Equal(t, 2, git.callCount)

	next := &portainer.Source{Name: "Other", Type: portainer.SourceTypeGit, Git: &gittypes.GitSource{URL: "https://github.com/org/other"}}
	require.NoError(t, db.Source().Create(admin, next))
	rr = sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, fmt.Appendf(nil, `{"SourceID":%d}`, next.ID), "")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	wf, err := db.Workflow().Read(stack.WorkflowID)
	require.NoError(t, err)
	require.Equal(t, next.ID, wf.Artifacts[0].Files[0].SourceID)
	untouched, err := db.Source().Read(admin, id)
	require.NoError(t, err)
	require.Equal(t, credential.ID, untouched.Git.Authentication.GitCredentialID)
}
