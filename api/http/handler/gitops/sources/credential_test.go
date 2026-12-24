package sources

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/gitops/credentials"

	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

const savedToken = "saved-account-pat"

func seedCredential(t *testing.T, store dataservices.DataStore, users ...portainer.UserID) *credentials.Credential {
	t.Helper()
	credential := &credentials.Credential{
		Name: "Test account", Provider: "github", ServerURL: "https://github.com",
		Username: "saved-user", Scopes: []string{"org"}, UserAccesses: users,
	}
	conn := store.Connection()
	require.NoError(t, conn.UpdateTx(func(tx portainer.Transaction) error {
		return credentials.New(conn).Save(tx, credential, savedToken)
	}))
	return credential
}

func serveSourceRequest(t *testing.T, h *Handler, req *http.Request, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	require.NotContains(t, rr.Body.String(), savedToken)
	require.Equal(t, wantStatus, rr.Code, rr.Body.String())
	return rr
}

func readSourceAuth(t *testing.T, store dataservices.DataStore, id portainer.SourceID) *portainer.Source {
	t.Helper()
	var src *portainer.Source
	require.NoError(t, store.ViewTx(func(tx dataservices.DataStoreTx) error {
		var err error
		src, err = tx.Source().Read(adminUserContext, id)
		return err
	}))
	return src
}

func TestSavedCredentialSourceLifecycle(t *testing.T) {
	t.Parallel()
	_, store := datastore.MustNewTestStore(t, false, true)
	c := seedCredential(t, store)
	git := &stubGitService{}
	h := newTestHandlerWithGit(t, store, git)
	body := fmt.Sprintf(`{"url":"https://github.com/org/app.git","credentialId":%d,"public":true}`, c.ID)
	req := httptest.NewRequest(http.MethodPost, "/gitops/sources/test", strings.NewReader(body))
	serveSourceRequest(t, h, withSecurityContext(req, 1), http.StatusOK)
	require.Equal(t, "https://github.com/org/app", git.lastURL)
	require.Equal(t, savedToken, git.lastPass)
	require.True(t, git.hardRefresh)

	// Testing without .git or with a trailing slash uses the exact same canonical non-.git URL.
	for _, url := range []string{"https://github.com/org/app", "https://github.com/org/app/"} {
		testBody := fmt.Sprintf(`{"url":%q,"credentialId":%d}`, url, c.ID)
		testReq := httptest.NewRequest(http.MethodPost, "/gitops/sources/test", strings.NewReader(testBody))
		serveSourceRequest(t, h, withSecurityContext(testReq, 1), http.StatusOK)
		require.Equal(t, "https://github.com/org/app", git.lastURL)
	}
	git.callCount = 1

	rr := serveSourceRequest(t, h, buildCreateReq(t, 1, []byte(body)), http.StatusCreated)
	var src portainer.Source
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &src))
	require.Equal(t, "https://github.com/org/app", git.lastURL)
	require.Equal(t, "saved-user", git.lastUser)
	require.Equal(t, savedToken, git.lastPass)
	require.Equal(t, 2, git.callCount)
	stored := readSourceAuth(t, store, src.ID)
	require.Equal(t, c.ID, stored.Git.Authentication.GitCredentialID)
	require.Empty(t, stored.Git.Authentication.Password)
	rr = serveSourceRequest(t, h, buildGetReq(t, 1, fmt.Sprint(src.ID)), http.StatusOK)
	detail := decodeSourceDetail(t, rr)
	require.Equal(t, &gitAuthInfo{Username: "saved-user", CredentialID: c.ID}, detail.Connection.Authentication)
	require.NotContains(t, rr.Body.String(), "password")

	// A source reader may retest an unchanged connection after token rotation.
	conn := store.Connection()
	require.NoError(t, conn.UpdateTx(func(tx portainer.Transaction) error {
		return credentials.New(conn).Save(tx, c, "rotated-pat")
	}))
	id := int(src.ID)
	testReq := buildSourceTestConnectionReq(t, 2, portainer.StandardUserRole, id, nil)
	rr = serveSourceRequest(t, h, testReq, http.StatusOK)
	require.NotContains(t, rr.Body.String(), "rotated-pat")
	require.Equal(t, "rotated-pat", git.lastPass)

	for _, payload := range []string{`{"name":"renamed"}`, `{"authentication":{}}`, `{"authentication":{"password":"[REDACTED]"}}`} {
		serveSourceRequest(t, h, buildUpdateReq(t, 1, id, []byte(payload)), http.StatusOK)
		require.Equal(t, c.ID, readSourceAuth(t, store, src.ID).Git.Authentication.GitCredentialID)
	}

	inline := []byte(`{"authentication":{"username":"another","password":"inline-token"}}`)
	rr = serveSourceRequest(t, h, buildUpdateReq(t, 1, id, inline), http.StatusOK)
	require.NotContains(t, rr.Body.String(), "inline-token")
	auth := readSourceAuth(t, store, src.ID).Git.Authentication
	require.Zero(t, auth.GitCredentialID)
	require.Equal(t, "another", auth.Username)
	require.Equal(t, "inline-token", auth.Password)
	link := []byte(fmt.Sprintf(`{"credentialId":%d}`, c.ID))
	serveSourceRequest(t, h, buildUpdateReq(t, 1, id, link), http.StatusOK)
	require.Equal(t, "rotated-pat", git.lastPass)
	require.Empty(t, readSourceAuth(t, store, src.ID).Git.Authentication.Password)
	serveSourceRequest(t, h, buildUpdateReq(t, 1, id, []byte(`{"clearAuthentication":true}`)), http.StatusOK)
	require.Nil(t, readSourceAuth(t, store, src.ID).Git.Authentication)
	require.Empty(t, git.lastPass)
}

func TestSavedCredentialRequiresSourceWriteAndCredentialUse(t *testing.T) {
	t.Parallel()
	_, store := datastore.MustNewTestStore(t, false, true)
	const ownerID portainer.UserID = 2
	c := seedCredential(t, store, ownerID)
	git := &stubGitService{}
	h := newTestHandlerWithGit(t, store, git)
	// Non-admins cannot re-delegate a restricted shared credential to all users via a public source.
	publicBody := fmt.Sprintf(`{"url":"https://github.com/org/repo","credentialId":%d,"public":true}`, c.ID)
	publicReq := buildCreateReq(t, ownerID, []byte(publicBody))
	serveSourceRequest(t, h, withRoleSecurityContext(publicReq, ownerID, portainer.StandardUserRole), http.StatusForbidden)
	require.Zero(t, git.callCount)

	body := fmt.Sprintf(`{"url":"https://github.com/org/repo","credentialId":%d}`, c.ID)
	req := buildCreateReq(t, ownerID, []byte(body))
	rr := serveSourceRequest(t, h, withRoleSecurityContext(req, ownerID, portainer.StandardUserRole), http.StatusCreated)
	var src portainer.Source
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &src))
	id := int(src.ID)
	// Grant user 3 read access to the source via admin to verify read access does not grant credential rebinding.
	src.Public = true
	require.NoError(t, store.Source().Update(source.InsecureNewAdminContext(), src.ID, &src))
	git.callCount = 0

	// A readable source does not grant permission to rebind the credential.
	for _, payload := range []string{body, `{"authentication":{"password":"manual"}}`, `{"clearAuthentication":true}`} {
		testReq := buildSourceTestConnectionReq(t, 3, portainer.StandardUserRole, id, []byte(payload))
		serveSourceRequest(t, h, testReq, http.StatusForbidden)
		updateReq := buildUpdateReq(t, 3, id, []byte(payload))
		serveSourceRequest(t, h, withRoleSecurityContext(updateReq, 3, portainer.StandardUserRole), http.StatusForbidden)
	}
	for _, payload := range []string{`{"url":"https://github.com/other/repo"}`, `{"url":"https://gitlab.com/org/app"}`, `{"tlsSkipVerify":true}`, `{"authentication":{"username":"changed"}}`} {
		serveSourceRequest(t, h, buildSourceTestConnectionReq(t, 1, portainer.AdministratorRole, id, []byte(payload)), http.StatusBadRequest)
		serveSourceRequest(t, h, buildUpdateReq(t, 1, id, []byte(payload)), http.StatusBadRequest)
	}

	// An owner who has lost use permission cannot redirect a shared credential,
	// even within the allowed repository scope.
	c.UserAccesses = nil
	conn := store.Connection()
	require.NoError(t, conn.UpdateTx(func(tx portainer.Transaction) error {
		return credentials.New(conn).Save(tx, c, "")
	}))
	for _, payload := range []string{body, `{"url":"https://github.com/org/another"}`} {
		testReq := buildSourceTestConnectionReq(t, ownerID, portainer.StandardUserRole, id, []byte(payload))
		serveSourceRequest(t, h, testReq, http.StatusForbidden)
		updateReq := buildUpdateReq(t, ownerID, id, []byte(payload))
		serveSourceRequest(t, h, withRoleSecurityContext(updateReq, ownerID, portainer.StandardUserRole), http.StatusForbidden)
	}
	for _, path := range []string{"/gitops/sources/test", "/gitops/sources/git"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		serveSourceRequest(t, h, withRoleSecurityContext(req, ownerID, portainer.StandardUserRole), http.StatusForbidden)
	}
	require.Zero(t, git.callCount)
	require.Equal(t, "https://github.com/org/repo", readSourceAuth(t, store, src.ID).Git.URL)
}

func TestSavedCredentialFailedUpdateDoesNotReplacePAT(t *testing.T) {
	t.Parallel()
	_, store := datastore.MustNewTestStore(t, false, true)
	id := seedAuthenticatedGitSource(t, store)
	c := seedCredential(t, store)
	git := &stubGitService{listRefsErr: errors.New("invalid token " + savedToken)}
	h := newTestHandlerWithGit(t, store, git)
	link := []byte(fmt.Sprintf(`{"credentialId":%d}`, c.ID))
	serveSourceRequest(t, h, buildUpdateReq(t, 1, int(id), link), http.StatusBadRequest)
	require.Equal(t, savedToken, git.lastPass)
	require.True(t, git.hardRefresh)
	require.Equal(t, "stored-valid-pat", readSourceAuth(t, store, id).Git.Authentication.Password)
}

func TestSavedCredentialRejectsAmbiguousAuthentication(t *testing.T) {
	t.Parallel()
	for _, id := range []int{0, -1} {
		require.Error(t, (&GitSourceCreatePayload{URL: "https://github.com/org/app", CredentialID: &id}).Validate(nil))
		require.Error(t, (&GitSourceUpdatePayload{CredentialID: &id}).Validate(nil))
	}
	require.Error(t, (&GitSourceCreatePayload{URL: "https://github.com/org/app", CredentialID: new(1), Authentication: &GitAuthenticationPayload{}}).Validate(nil))
	require.Error(t, (&GitSourceUpdatePayload{CredentialID: new(1), Authentication: &GitAuthenticationUpdatePayload{}}).Validate(nil))
	require.Error(t, (&GitSourceUpdatePayload{CredentialID: new(1), ClearAuthentication: true}).Validate(nil))
}

func TestSourceUpdateRejectsCredentialRotatedDuringVerification(t *testing.T) {
	t.Parallel()
	_, store := datastore.MustNewTestStore(t, false, true)
	id := seedAuthenticatedGitSource(t, store)
	c := seedCredential(t, store)
	conn := store.Connection()
	git := &stubGitService{onListRefs: func() {
		require.NoError(t, conn.UpdateTx(func(tx portainer.Transaction) error {
			return credentials.New(conn).Save(tx, c, "rotated-token")
		}))
	}}
	h := newTestHandlerWithGit(t, store, git)
	link := []byte(fmt.Sprintf(`{"credentialId":%d}`, c.ID))
	serveSourceRequest(t, h, buildUpdateReq(t, 1, int(id), link), http.StatusConflict)
	require.Equal(t, savedToken, git.lastPass)
	require.Equal(t, "stored-valid-pat", readSourceAuth(t, store, id).Git.Authentication.Password)
}

func TestSourceUpdatePreservesConcurrentConnectionChanges(t *testing.T) {
	t.Parallel()
	_, store := datastore.MustNewTestStore(t, false, true)
	id := seedAuthenticatedGitSource(t, store)
	c := seedCredential(t, store)
	const concurrentURL = "https://github.com/org/concurrent"
	git := &stubGitService{onListRefs: func() {
		require.NoError(t, store.UpdateTx(func(tx dataservices.DataStoreTx) error {
			src, err := tx.Source().Read(adminUserContext, id)
			if err != nil {
				return err
			}
			src.Git.URL = concurrentURL
			return tx.Source().Update(adminUserContext, id, src)
		}))
	}}
	h := newTestHandlerWithGit(t, store, git)

	// Even an explicit URL in the request must not overwrite another editor
	// when the connection changed between the initial read and write.
	payload := []byte(fmt.Sprintf(`{"url":"https://github.com/org/updated","credentialId":%d}`, c.ID))
	serveSourceRequest(t, h, buildUpdateReq(t, 1, int(id), payload), http.StatusConflict)
	src := readSourceAuth(t, store, id)
	require.Equal(t, concurrentURL, src.Git.URL)
	require.Equal(t, "stored-valid-pat", src.Git.Authentication.Password)
}

func TestSourceStatusIgnoresSupersededConnection(t *testing.T) {
	t.Parallel()
	_, store := datastore.MustNewTestStore(t, false, true)
	id := seedAuthenticatedGitSource(t, store)
	h := newTestHandlerWithGit(t, store, &stubGitService{})
	old := readSourceAuth(t, store, id)
	require.NoError(t, store.UpdateTx(func(tx dataservices.DataStoreTx) error {
		src, err := tx.Source().Read(adminUserContext, id)
		if err != nil {
			return err
		}
		src.Git.Authentication.Password = "new-pat"
		src.Status = portainer.SourceStatusUnknown
		return tx.Source().Update(adminUserContext, id, src)
	}))
	latest, err := h.testAndSaveSourceConnection(t.Context(), adminUserContext, old)
	require.NoError(t, err)
	require.Equal(t, "new-pat", latest.Git.Authentication.Password)
	require.Equal(t, portainer.SourceStatusUnknown, readSourceAuth(t, store, id).Status)
}
