package credentials

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/datastore"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/http/security"

	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

const (
	testCredentialPath = "/gitops/credentials"
	initialToken       = "synthetic-initial-pat"
	rotatedToken       = "synthetic-rotated-pat"
	inlineToken        = "synthetic-inline-pat"
	repoA              = "https://github.com/operations/app-a"
	repoB              = "https://github.com/operations/app-b"
)

type gitCheck struct {
	url, username, password string
	skipTLS                 bool
}

type testGit struct {
	portainer.GitService
	mu      sync.Mutex
	calls   []gitCheck
	reject  string
	onCheck func()
}

func (g *testGit) ListRefs(_ context.Context, url, username, password string, _, skipTLS bool) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, gitCheck{url, username, password, skipTLS})
	if g.onCheck != nil {
		g.onCheck()
	}
	if g.reject == url {
		// A provider's error may include sensitive details. It must not be sent to the client.
		return nil, errors.New("remote rejected token " + password)
	}
	return []string{"refs/heads/main"}, nil
}

type fixture struct {
	store *datastore.Store
	h     http.Handler
	git   *testGit
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Setenv("PORTAINER_GIT_CREDENTIAL_KEY_FILE", "")
	_, store := datastore.MustNewTestStore(t, false, false)
	require.NoError(t, store.User().Create(&portainer.User{Username: "administrator", Role: portainer.AdministratorRole}))
	for _, name := range []string{"direct", "team-member", "other"} {
		require.NoError(t, store.User().Create(&portainer.User{Username: name, Role: portainer.StandardUserRole}))
	}
	require.NoError(t, store.Team().Create(&portainer.Team{Name: "deployment"}))
	require.NoError(t, store.TeamMembership().Create(&portainer.TeamMembership{TeamID: 1, UserID: 3}))
	git := &testGit{}
	return &fixture{store, NewHandler(store, git), git}
}

func (f *fixture) request(t *testing.T, id portainer.UserID, method, route string, payload any, status int) []byte {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(method, testCredentialPath+route, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	user, err := f.store.User().Read(id)
	require.NoError(t, err)
	memberships, err := f.store.TeamMembership().TeamMembershipsByUserID(id)
	require.NoError(t, err)
	ctx := &security.RestrictedRequestContext{
		UserID: id, User: user, IsAdmin: user.Role == portainer.AdministratorRole, UserMemberships: memberships,
	}
	req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: id}))
	req = req.WithContext(security.StoreRestrictedRequestContext(req, ctx))
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	for _, secret := range []string{initialToken, inlineToken, rotatedToken, "sealedToken"} {
		require.NotContains(t, rec.Body.String(), secret)
	}
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.Equal(t, status, rec.Code, rec.Body.String())
	return rec.Body.Bytes()
}

func (f *fixture) addSource(t *testing.T, url string) portainer.SourceID {
	t.Helper()
	return f.addSourceWithAuth(t, url, &gittypes.GitAuthentication{Username: "deployer", Password: inlineToken})
}

func (f *fixture) addSourceWithAuth(t *testing.T, url string, auth *gittypes.GitAuthentication) portainer.SourceID {
	t.Helper()
	s := &portainer.Source{
		Type: portainer.SourceTypeGit, Name: gittypes.RepoName(url),
		Git: &gittypes.GitSource{URL: url, Authentication: auth},
	}
	require.NoError(t, f.store.Source().Create(source.InsecureNewAdminContext(), s))
	return s.ID
}

func (f *fixture) assertSource(t *testing.T, id portainer.SourceID, credentialID int, expectedToken string) {
	t.Helper()
	s, err := f.store.Source().Read(source.InsecureNewAdminContext(), id)
	require.NoError(t, err)
	require.NotNil(t, s.Git.Authentication)
	require.Equal(t, credentialID, s.Git.Authentication.GitCredentialID)
	if credentialID > 0 {
		require.Empty(t, s.Git.Authentication.Password)
		var stored portainer.Source
		conn := f.store.Connection()
		require.NoError(t, conn.GetObject(source.BucketName, conn.ConvertToKey(int(id)), &stored))
		require.Equal(t, &gittypes.GitAuthentication{GitCredentialID: credentialID}, stored.Git.Authentication)
	}
	user, token, err := gittypes.ResolveCredentials(s.Git.Authentication, s.Git.URL, s.Git.TLSSkipVerify)
	require.NoError(t, err)
	require.Equal(t, "deployer", user)
	require.Equal(t, expectedToken, token)
}

type listedCredential struct {
	ID           int
	Version      uint64
	CanManage    bool
	Status       string
	UserAccesses []int
	TeamAccesses []int
	Sources      []struct{ ID portainer.SourceID }
	Workflows    []struct{ ID portainer.WorkflowID }
	History      []struct{ Action string }
}

func (f *fixture) onlyCredential(t *testing.T, userID portainer.UserID) listedCredential {
	t.Helper()
	data := f.request(t, userID, http.MethodGet, "", nil, http.StatusOK)
	var list []listedCredential
	require.NoError(t, json.Unmarshal(data, &list))
	require.Len(t, list, 1)
	return list[0]
}

func testCredentialPayload() map[string]any {
	return map[string]any{
		"name": "Deploy bot", "provider": "github", "serverUrl": "https://github.com",
		"username": "deployer", "scopes": []string{"operations"}, "userAccesses": []int{2}, "teamAccesses": []int{1},
		"token": initialToken,
	}
}

func TestCredentialVisibilityAndManagement(t *testing.T) {
	f := newFixture(t)
	f.request(t, 1, http.MethodPost, "", testCredentialPayload(), http.StatusCreated)
	admin := f.onlyCredential(t, 1)
	require.Positive(t, admin.ID)
	require.Positive(t, admin.Version)
	require.True(t, admin.CanManage)
	require.Equal(t, []int{2}, admin.UserAccesses)
	require.Equal(t, []int{1}, admin.TeamAccesses)
	require.NotEmpty(t, admin.History)
	require.JSONEq(t, "[]", string(f.request(t, 4, http.MethodGet, "", nil, http.StatusOK)))
	path := fmt.Sprintf("/%d", admin.ID)
	for _, id := range []portainer.UserID{2, 3} {
		item := f.onlyCredential(t, id)
		require.Equal(t, admin.ID, item.ID)
		require.False(t, item.CanManage)
		require.Empty(t, item.UserAccesses)
		require.Empty(t, item.TeamAccesses)
		require.Empty(t, item.History)
		f.request(t, id, http.MethodGet, "/candidates", nil, http.StatusForbidden)
		f.request(t, id, http.MethodPost, "", testCredentialPayload(), http.StatusForbidden)
		f.request(t, id, http.MethodPost, "/test", testCredentialPayload(), http.StatusForbidden)
		f.request(t, id, http.MethodPut, path, testCredentialPayload(), http.StatusForbidden)
		f.request(t, id, http.MethodPost, path+"/assign", nil, http.StatusForbidden)
		f.request(t, id, http.MethodDelete, path, nil, http.StatusForbidden)
	}
	f.request(t, 1, http.MethodDelete, path, nil, http.StatusNoContent)
	require.JSONEq(t, "[]", string(f.request(t, 1, http.MethodGet, "", nil, http.StatusOK)))
}

func TestSaveAsCredentialMigratesOnlyAfterValidation(t *testing.T) {
	f := newFixture(t)
	id := f.addSource(t, repoA)
	wf := &portainer.Workflow{Name: "Private delivery", Artifacts: []portainer.Artifact{{Files: []portainer.ArtifactFile{{SourceID: id}, {SourceID: id}}}}}
	require.NoError(t, f.store.Workflow().Create(wf))
	f.request(t, 1, http.MethodGet, "/candidates", nil, http.StatusOK)
	payload := testCredentialPayload()
	delete(payload, "token")
	payload["sourceId"] = id
	payload["serverUrl"] = "https://gitlab.com"
	f.request(t, 1, http.MethodPost, "", payload, http.StatusBadRequest)
	require.Empty(t, f.git.calls)
	payload["serverUrl"] = "https://github.com"
	payload["repoUrl"] = repoB
	f.request(t, 1, http.MethodPost, "/test", payload, http.StatusBadRequest)
	require.Empty(t, f.git.calls)
	delete(payload, "repoUrl")
	f.git.reject = repoA
	f.request(t, 1, http.MethodPost, "", payload, http.StatusBadRequest)
	f.assertSource(t, id, 0, inlineToken)
	require.JSONEq(t, "[]", string(f.request(t, 1, http.MethodGet, "", nil, http.StatusOK)))
	f.git.reject = ""
	f.request(t, 1, http.MethodPost, "", payload, http.StatusCreated)
	require.Equal(t, []gitCheck{{repoA, "deployer", inlineToken, false}, {repoA, "deployer", inlineToken, false}}, f.git.calls)
	cred := f.onlyCredential(t, 1)
	require.Len(t, cred.Sources, 1)
	require.Equal(t, id, cred.Sources[0].ID)
	require.Len(t, cred.Workflows, 1)
	require.Equal(t, wf.ID, cred.Workflows[0].ID)
	allowed := f.onlyCredential(t, 2)
	require.Empty(t, allowed.Sources)
	require.Empty(t, allowed.Workflows)
	f.assertSource(t, id, cred.ID, inlineToken)
	f.request(t, 1, http.MethodDelete, fmt.Sprintf("/%d", cred.ID), nil, http.StatusConflict)
}

type testCheckResponse struct {
	Success bool
	Results []struct {
		Success bool
		Error   string
	}
}

func (f *fixture) assign(t *testing.T, cred listedCredential, ids []portainer.SourceID, dryRun bool, status int) testCheckResponse {
	t.Helper()
	body := map[string]any{"version": cred.Version, "sourceIds": ids, "dryRun": dryRun}
	data := f.request(t, 1, http.MethodPost, fmt.Sprintf("/%d/assign", cred.ID), body, status)
	var check testCheckResponse
	if status == http.StatusOK {
		require.NoError(t, json.Unmarshal(data, &check))
		require.Len(t, check.Results, len(ids))
	}
	return check
}

func TestAssignAndRotateAtomically(t *testing.T) {
	f := newFixture(t)
	a, b := f.addSource(t, repoA), f.addSource(t, repoB)
	f.request(t, 1, http.MethodPost, "", testCredentialPayload(), http.StatusCreated)
	cred := f.onlyCredential(t, 1)
	path := fmt.Sprintf("/%d", cred.ID)
	assign := func(dryRun, expectedSuccess bool) {
		t.Helper()
		v := f.assign(t, cred, []portainer.SourceID{a, b}, dryRun, http.StatusOK)
		require.Equal(t, expectedSuccess, v.Success)
		require.ElementsMatch(t, []bool{true, expectedSuccess}, []bool{v.Results[0].Success, v.Results[1].Success})
	}
	assign(true, true)
	f.assertSource(t, a, 0, inlineToken)
	f.assertSource(t, b, 0, inlineToken)
	f.git.reject = repoB
	assign(false, false)
	f.assertSource(t, a, 0, inlineToken)
	f.assertSource(t, b, 0, inlineToken)
	f.git.reject = ""
	assign(false, true)
	f.assertSource(t, a, cred.ID, initialToken)
	f.assertSource(t, b, cred.ID, initialToken)

	cred = f.onlyCredential(t, 1)
	payload := testCredentialPayload()
	payload["version"], payload["token"] = cred.Version, rotatedToken
	f.git.reject = repoB
	f.request(t, 1, http.MethodPut, path, payload, http.StatusBadRequest)
	f.assertSource(t, a, cred.ID, initialToken)
	f.assertSource(t, b, cred.ID, initialToken)
	require.Equal(t, cred.Version, f.onlyCredential(t, 1).Version)
	f.git.reject = ""
	f.git.calls = nil
	f.request(t, 1, http.MethodPut, path, payload, http.StatusOK)
	require.ElementsMatch(t, []gitCheck{{repoA, "deployer", rotatedToken, false}, {repoB, "deployer", rotatedToken, false}}, f.git.calls)
	f.assertSource(t, a, cred.ID, rotatedToken)
	f.assertSource(t, b, cred.ID, rotatedToken)
	require.Greater(t, f.onlyCredential(t, 1).Version, cred.Version)
	f.request(t, 1, http.MethodPut, path, payload, http.StatusConflict)
}

func TestCredentialTestUsesStoredTokenOnlyForPermittedRepositories(t *testing.T) {
	f := newFixture(t)
	f.request(t, 1, http.MethodPost, "", testCredentialPayload(), http.StatusCreated)
	cred := f.onlyCredential(t, 1)
	payload := testCredentialPayload()
	delete(payload, "token")
	payload["id"], payload["version"], payload["repoUrl"] = cred.ID, cred.Version, repoA
	result := f.request(t, 1, http.MethodPost, "/test", payload, http.StatusOK)
	var check struct{ Success bool }
	require.NoError(t, json.Unmarshal(result, &check))
	require.True(t, check.Success)
	require.Equal(t, []gitCheck{{repoA, "deployer", initialToken, false}}, f.git.calls)

	// An unsaved change must not broaden the stored token's permitted repositories.
	payload["scopes"], payload["repoUrl"] = []string{}, "https://github.com/other/repo"
	f.request(t, 1, http.MethodPost, "/test", payload, http.StatusBadRequest)
	require.Len(t, f.git.calls, 1)

	// Changing the server without supplying a new token must never send the old token there.
	payload["serverUrl"], payload["repoUrl"] = "https://gitlab.com", "https://gitlab.com/operations/app-a"
	f.request(t, 1, http.MethodPost, "/test", payload, http.StatusBadRequest)
	require.Len(t, f.git.calls, 1)
	require.Equal(t, cred.Version, f.onlyCredential(t, 1).Version)
}

func TestCredentialTestNormalizesRepoURLWithoutDotGit(t *testing.T) {
	f := newFixture(t)
	f.request(t, 1, http.MethodPost, "", testCredentialPayload(), http.StatusCreated)
	cred := f.onlyCredential(t, 1)

	for _, rawURL := range []string{
		repoA,
		repoA + ".git",
		repoA + ".git/",
		"https://GITHUB.COM/operations/app-a/",
	} {
		f.git.calls = nil
		payload := testCredentialPayload()
		delete(payload, "token")
		payload["id"], payload["version"], payload["repoUrl"] = cred.ID, cred.Version, rawURL
		data := f.request(t, 1, http.MethodPost, "/test", payload, http.StatusOK)
		var resp struct {
			Success bool
			Results []struct {
				URL     string
				Success bool
			}
		}
		require.NoError(t, json.Unmarshal(data, &resp))
		require.True(t, resp.Success)
		require.Len(t, resp.Results, 1)
		require.Equal(t, repoA, resp.Results[0].URL)
		require.Equal(t, []gitCheck{{repoA, "deployer", initialToken, false}}, f.git.calls)
	}
}

func TestAssignRejectsSourceChangedDuringValidation(t *testing.T) {
	f := newFixture(t)
	id := f.addSource(t, repoA)
	f.request(t, 1, http.MethodPost, "", testCredentialPayload(), http.StatusCreated)
	cred := f.onlyCredential(t, 1)
	admin := source.InsecureNewAdminContext()
	src, err := f.store.Source().Read(admin, id)
	require.NoError(t, err)
	src.Git.URL = repoB
	var updateErr error
	f.git.onCheck = func() {
		updateErr = f.store.Source().Update(admin, id, src)
	}
	f.assign(t, cred, []portainer.SourceID{id}, false, http.StatusConflict)
	require.NoError(t, updateErr)
	require.Len(t, f.git.calls, 1)
	f.assertSource(t, id, 0, inlineToken)
	current, err := f.store.Source().Read(admin, id)
	require.NoError(t, err)
	require.Equal(t, repoB, current.Git.URL)
}

func TestAssignmentRejectsIncompatibleSourceSettingsBeforeGit(t *testing.T) {
	f := newFixture(t)
	admin := source.InsecureNewAdminContext()
	id := f.addSource(t, repoA)
	src, err := f.store.Source().Read(admin, id)
	require.NoError(t, err)
	src.Git.TLSSkipVerify = true
	require.NoError(t, f.store.Source().Update(admin, id, src))
	ids := []portainer.SourceID{
		id,
		f.addSource(t, "https://github.com/operations-other/repo"),
		f.addSource(t, "https://gitlab.com/operations/repo"),
	}
	f.request(t, 1, http.MethodPost, "", testCredentialPayload(), http.StatusCreated)
	cred := f.onlyCredential(t, 1)
	check := f.assign(t, cred, ids, false, http.StatusOK)
	require.False(t, check.Success)
	for _, result := range check.Results {
		require.NotEmpty(t, result.Error)
	}
	require.Empty(t, f.git.calls)
	for _, id := range ids {
		f.assertSource(t, id, 0, inlineToken)
	}
}

func TestAssignmentPreventsDuplicateSources(t *testing.T) {
	f := newFixture(t)
	a := f.addSource(t, repoA)
	b := f.addSourceWithAuth(t, repoA+".git", &gittypes.GitAuthentication{Username: "deployer", Password: initialToken})
	f.request(t, 1, http.MethodPost, "", testCredentialPayload(), http.StatusCreated)
	cred := f.onlyCredential(t, 1)
	check := f.assign(t, cred, []portainer.SourceID{a, b}, true, http.StatusOK)
	require.False(t, check.Success)
	f.assertSource(t, a, 0, inlineToken)
	f.assertSource(t, b, 0, initialToken)
}

func TestAssignmentRollsBackOnDuplicateCreatedWhileTesting(t *testing.T) {
	f := newFixture(t)
	a, b := f.addSource(t, repoA), f.addSource(t, repoB)
	f.request(t, 1, http.MethodPost, "", testCredentialPayload(), http.StatusCreated)
	cred := f.onlyCredential(t, 1)
	// Another request creates a conflicting binding between the initial checks and commit.
	var createErr error
	f.git.onCheck = sync.OnceFunc(func() {
		createErr = f.store.Source().Create(source.InsecureNewAdminContext(), &portainer.Source{
			Name: "New binding", Type: portainer.SourceTypeGit,
			Git: &gittypes.GitSource{URL: repoB, Authentication: &gittypes.GitAuthentication{GitCredentialID: cred.ID}},
		})
	})
	f.assign(t, cred, []portainer.SourceID{a, b}, false, http.StatusConflict)
	require.NoError(t, createErr)
	f.assertSource(t, a, 0, inlineToken)
	f.assertSource(t, b, 0, inlineToken)
	require.Len(t, f.onlyCredential(t, 1).Sources, 1)
}

func TestExpiringCredentialAndMetadataUpdate(t *testing.T) {
	f := newFixture(t)
	payload := testCredentialPayload()
	payload["expiresAt"] = time.Now().UTC().AddDate(0, 0, 7).Format(time.DateOnly)
	f.request(t, 1, http.MethodPost, "", payload, http.StatusCreated)
	cred := f.onlyCredential(t, 1)
	require.Equal(t, "expiring", cred.Status)
	f.request(t, 1, http.MethodPost, "", payload, http.StatusConflict)
	delete(payload, "token")
	payload["name"], payload["version"] = "Renamed", cred.Version
	payload["expiresAt"] = ""
	f.request(t, 1, http.MethodPut, fmt.Sprintf("/%d", cred.ID), payload, http.StatusOK)
	updated := f.onlyCredential(t, 1)
	require.Equal(t, "unknown", updated.Status)
	require.Greater(t, updated.Version, cred.Version)
	require.Empty(t, f.git.calls)
	id := f.addSourceWithAuth(t, repoA, &gittypes.GitAuthentication{GitCredentialID: cred.ID})
	f.assertSource(t, id, cred.ID, initialToken)
}

func TestCredentialRejectsGrantsToUnknownUsersAndTeams(t *testing.T) {
	f := newFixture(t)
	for _, field := range []string{"userAccesses", "teamAccesses"} {
		payload := testCredentialPayload()
		payload[field] = []int{99}
		f.request(t, 1, http.MethodPost, "", payload, http.StatusBadRequest)
	}
	require.JSONEq(t, "[]", string(f.request(t, 1, http.MethodGet, "", nil, http.StatusOK)))
}

func TestRotateTokenSucceedsAfterGrantedUserOrTeamDeleted(t *testing.T) {
	f := newFixture(t)
	f.request(t, 1, http.MethodPost, "", testCredentialPayload(), http.StatusCreated)
	cred := f.onlyCredential(t, 1)
	require.Equal(t, []int{2}, cred.UserAccesses)
	require.Equal(t, []int{1}, cred.TeamAccesses)

	// Simulate pre-existing DB or concurrent user/team deletion without pruning.
	require.NoError(t, f.store.User().Delete(2))
	require.NoError(t, f.store.Team().Delete(1))

	// List must filter vanished grants out for admins.
	listed := f.onlyCredential(t, 1)
	require.Empty(t, listed.UserAccesses)
	require.Empty(t, listed.TeamAccesses)

	// Even if a stale admin form submits the previously granted deleted IDs,
	// rotating the PAT must succeed and prune them from storage.
	rotate := testCredentialPayload()
	rotate["version"] = cred.Version
	rotate["token"] = rotatedToken
	f.request(t, 1, http.MethodPut, fmt.Sprintf("/%d", cred.ID), rotate, http.StatusOK)

	updated := f.onlyCredential(t, 1)
	require.Equal(t, cred.Version+1, updated.Version)
	require.Empty(t, updated.UserAccesses)
	require.Empty(t, updated.TeamAccesses)

	// Adding a brand-new unknown user/team ID on update must still be rejected.
	badGrant := testCredentialPayload()
	badGrant["version"] = updated.Version
	badGrant["userAccesses"] = []int{999}
	badGrant["teamAccesses"] = []int{}
	delete(badGrant, "token")
	f.request(t, 1, http.MethodPut, fmt.Sprintf("/%d", cred.ID), badGrant, http.StatusBadRequest)
}
