package stacks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/filesystem"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/git/update"
	"github.com/portainer/portainer/api/gitops/credentials"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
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

type redeployCredentialGitService struct {
	mockStackGitService
	entryPoint string
	newContent string
	newHash    string
	onClone    func()
}

func (m *redeployCredentialGitService) CloneRepository(_ context.Context, destination, _, _, username, password string, _ bool) error {
	m.lastUser, m.lastPass = username, password
	target := filepath.Join(destination, filepath.FromSlash(m.entryPoint))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, []byte(m.newContent), 0o600); err != nil {
		return err
	}
	if m.onClone != nil {
		m.onClone()
	}
	return nil
}

func (m *redeployCredentialGitService) LatestCommitID(_ context.Context, _, _, username, password string, _ bool) (string, error) {
	m.callCount++
	m.lastUser, m.lastPass = username, password
	if m.newHash != "" {
		return m.newHash, nil
	}
	return "new-commit-hash", nil
}

type countingComposeDeployer struct {
	stubStackDeployer
	calls atomic.Int32
}

func (d *countingComposeDeployer) DeployComposeStack(_ context.Context, _ *portainer.Stack, _ *portainer.Endpoint, _ []portainer.Registry, _, _, _ bool) error {
	d.calls.Add(1)
	return nil
}

type countingKubeDeployer struct {
	portainer.KubernetesDeployer
	calls     atomic.Int32
	deployErr error
	onDeploy  func()
}

func (d *countingKubeDeployer) Deploy(_ context.Context, _ portainer.UserID, _ *portainer.Endpoint, _ []string, _ string) (string, error) {
	d.calls.Add(1)
	if d.onDeploy != nil {
		d.onDeploy()
	}
	return "", d.deployErr
}

func sendStackGitRedeployReq(t *testing.T, handler *Handler, stackID portainer.StackID, endpointID portainer.EndpointID, rawJSON []byte) *httptest.ResponseRecorder {
	t.Helper()
	url := fmt.Sprintf("/stacks/%d/git/redeploy?endpointId=%d", stackID, endpointID)
	req := httptest.NewRequest(http.MethodPut, url, bytes.NewReader(rawJSON))
	req.Header.Set("Content-Type", "application/json")
	token := &portainer.TokenData{ID: 1, Username: "admin", Role: portainer.AdministratorRole}
	req = req.WithContext(security.StoreTokenData(req, token))
	req = req.WithContext(security.StoreRestrictedRequestContext(req, &security.RestrictedRequestContext{
		IsAdmin: true,
		UserID:  1,
		User:    &portainer.User{ID: 1, Username: "admin", Role: portainer.AdministratorRole},
	}))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func TestStackGitRedeploySyncWithCredentialRotation(t *testing.T) {
	t.Parallel()

	setupRedeploy := func(t *testing.T, stackType portainer.StackType, entryPoint, oldContent, newContent string) (
		*Handler, portainer.StackID, portainer.EndpointID, portainer.SourceID, string, *redeployCredentialGitService, func(string), *credentials.Credential,
	) {
		t.Helper()
		gitSvc := &redeployCredentialGitService{
			entryPoint: entryPoint,
			newContent: newContent,
			newHash:    "new-commit-hash",
		}
		handler, db, stack, sourceID, ep := setupGitStackUpdateTest(t, gitSvc)
		fileService, err := filesystem.NewService(t.TempDir(), "")
		require.NoError(t, err)
		handler.FileService = fileService

		projectPath := fileService.GetStackProjectPath(fmt.Sprintf("%d", stack.ID))
		entryFile := filepath.Join(projectPath, filepath.FromSlash(entryPoint))
		require.NoError(t, os.MkdirAll(filepath.Dir(entryFile), 0o755))
		require.NoError(t, os.WriteFile(entryFile, []byte(oldContent), 0o600))

		stack.Type = stackType
		stack.ProjectPath = projectPath
		stack.EntryPoint = entryPoint
		stack.AdditionalFiles = nil
		stack.Status = portainer.StackStatusActive
		stack.Namespace = "default"
		stack.CurrentDeploymentInfo = &portainer.StackDeploymentInfo{
			RepositoryURL:  "https://gitlab.internal/org/app-repo.git",
			ReferenceName:  "refs/heads/production",
			ConfigFilePath: entryPoint,
			ConfigHash:     "initialhash",
			SourceID:       sourceID,
		}
		require.NoError(t, db.Stack().Update(stack.ID, stack))

		admin := source.InsecureNewAdminContext()
		store := credentials.New(db.Connection())
		cred := &credentials.Credential{
			Name:      "Deploy",
			Provider:  "gitlab",
			ServerURL: "https://gitlab.internal",
			Username:  "bot",
			Scopes:    []string{"org"},
		}
		rotate := func(token string) {
			t.Helper()
			require.NoError(t, db.Connection().UpdateTx(func(tx portainer.Transaction) error {
				return store.Save(tx, cred, token)
			}))
		}
		rotate("initial-pat")

		src, err := db.Source().Read(admin, sourceID)
		require.NoError(t, err)
		src.Git.TLSSkipVerify = false
		src.Git.Authentication = &gittypes.GitAuthentication{GitCredentialID: cred.ID}
		require.NoError(t, db.Source().Update(admin, sourceID, src))

		return handler, stack.ID, ep.ID, sourceID, entryFile, gitSvc, rotate, cred
	}

	t.Run("compose rotation during clone returns 409, skips deploy, and restores filesystem", func(t *testing.T) {
		t.Parallel()
		oldYAML := "services:\n  app:\n    image: old:1\n"
		newYAML := "services:\n  app:\n    image: new:2\n"
		handler, stackID, epID, _, entryFile, gitSvc, rotate, _ := setupRedeploy(t, portainer.DockerComposeStack, "deploy/docker-compose.yml", oldYAML, newYAML)
		deployer := &countingComposeDeployer{}
		handler.StackDeployer = deployer
		gitSvc.onClone = func() { rotate("rotated-pat") }

		rr := sendStackGitRedeployReq(t, handler, stackID, epID, []byte(`{}`))
		require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
		require.Zero(t, deployer.calls.Load())

		gotContent, err := os.ReadFile(entryFile)
		require.NoError(t, err)
		require.Equal(t, oldYAML, string(gotContent))
		_, statErr := os.Stat(filepath.Dir(filepath.Dir(entryFile)) + "-old")
		require.ErrorIs(t, statErr, os.ErrNotExist)

		st, err := handler.DataStore.Stack().Read(stackID)
		require.NoError(t, err)
		require.Equal(t, portainer.StackStatusActive, st.Status)
		require.Equal(t, "initialhash", st.CurrentDeploymentInfo.ConfigHash)
		wf, err := handler.DataStore.Workflow().Read(st.WorkflowID)
		require.NoError(t, err)
		require.Equal(t, "initialhash", wf.Artifacts[0].Files[0].Hash)
	})

	t.Run("kubernetes rotation during clone returns 409, skips cluster deploy, and restores filesystem", func(t *testing.T) {
		t.Parallel()
		oldManifest := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: old\n"
		newManifest := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: new\n"
		handler, stackID, epID, _, entryFile, gitSvc, rotate, _ := setupRedeploy(t, portainer.KubernetesStack, "manifest.yml", oldManifest, newManifest)
		deployer := &countingKubeDeployer{}
		handler.KubernetesDeployer = deployer
		gitSvc.onClone = func() { rotate("rotated-pat") }

		rr := sendStackGitRedeployReq(t, handler, stackID, epID, []byte(`{}`))
		require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
		require.Zero(t, deployer.calls.Load(), "cluster deploy must not execute after source connection changed")

		gotContent, err := os.ReadFile(entryFile)
		require.NoError(t, err)
		require.Equal(t, oldManifest, string(gotContent))
		_, statErr := os.Stat(filepath.Dir(entryFile) + "-old")
		require.ErrorIs(t, statErr, os.ErrNotExist)

		st, err := handler.DataStore.Stack().Read(stackID)
		require.NoError(t, err)
		require.Equal(t, portainer.StackStatusActive, st.Status)
		require.Equal(t, "initialhash", st.CurrentDeploymentInfo.ConfigHash)
		wf, err := handler.DataStore.Workflow().Read(st.WorkflowID)
		require.NoError(t, err)
		require.Equal(t, "initialhash", wf.Artifacts[0].Files[0].Hash)
	})

	t.Run("kubernetes rotation during cluster apply persists deployed hash without overwriting rotated credential", func(t *testing.T) {
		t.Parallel()
		oldManifest := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: old\n"
		newManifest := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: new\n"
		handler, stackID, epID, sourceID, entryFile, _, rotate, cred := setupRedeploy(t, portainer.KubernetesStack, "manifest.yml", oldManifest, newManifest)
		deployer := &countingKubeDeployer{
			onDeploy: func() { rotate("rotated-during-apply-pat") },
		}
		handler.KubernetesDeployer = deployer

		rr := sendStackGitRedeployReq(t, handler, stackID, epID, []byte(`{}`))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		require.Equal(t, int32(1), deployer.calls.Load())

		gotContent, err := os.ReadFile(entryFile)
		require.NoError(t, err)
		require.Equal(t, newManifest, string(gotContent))
		_, statErr := os.Stat(filepath.Dir(entryFile) + "-old")
		require.ErrorIs(t, statErr, os.ErrNotExist)

		st, err := handler.DataStore.Stack().Read(stackID)
		require.NoError(t, err)
		require.Equal(t, portainer.StackStatusActive, st.Status)
		require.Equal(t, "new-commit-hash", st.CurrentDeploymentInfo.ConfigHash)
		wf, err := handler.DataStore.Workflow().Read(st.WorkflowID)
		require.NoError(t, err)
		require.Equal(t, "new-commit-hash", wf.Artifacts[0].Files[0].Hash)

		src, err := handler.DataStore.Source().Read(source.InsecureNewAdminContext(), sourceID)
		require.NoError(t, err)
		require.Equal(t, cred.ID, src.Git.Authentication.GitCredentialID)
		require.Equal(t, cred.Version, src.Git.Authentication.GitCredentialVersion)
		require.Equal(t, uint64(2), cred.Version)
	})

	t.Run("kubernetes deploy failure restores filesystem and preserves previous DB state", func(t *testing.T) {
		t.Parallel()
		oldManifest := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: old\n"
		newManifest := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: new\n"
		handler, stackID, epID, _, entryFile, _, _, _ := setupRedeploy(t, portainer.KubernetesStack, "manifest.yml", oldManifest, newManifest)
		deployer := &countingKubeDeployer{deployErr: errors.New("cluster unreachable")}
		handler.KubernetesDeployer = deployer

		rr := sendStackGitRedeployReq(t, handler, stackID, epID, []byte(`{}`))
		require.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())
		require.Equal(t, int32(1), deployer.calls.Load())

		gotContent, err := os.ReadFile(entryFile)
		require.NoError(t, err)
		require.Equal(t, oldManifest, string(gotContent))
		_, statErr := os.Stat(filepath.Dir(entryFile) + "-old")
		require.ErrorIs(t, statErr, os.ErrNotExist)

		st, err := handler.DataStore.Stack().Read(stackID)
		require.NoError(t, err)
		require.Equal(t, portainer.StackStatusActive, st.Status)
		require.Equal(t, "initialhash", st.CurrentDeploymentInfo.ConfigHash)
		wf, err := handler.DataStore.Workflow().Read(st.WorkflowID)
		require.NoError(t, err)
		require.Equal(t, "initialhash", wf.Artifacts[0].Files[0].Hash)
	})
}
