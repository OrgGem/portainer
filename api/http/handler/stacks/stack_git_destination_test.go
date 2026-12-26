package stacks

import (
	"net/http"
	"testing"

	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/stretchr/testify/require"
)

// The fixture's source authenticates with a stored PAT and skips TLS verification.
const storedPAT = "stored-valid-pat"

func TestStackUpdateGit_StoredPATStaysWithItsDestination(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"new host":            `{"RepositoryURL":"https://attacker.example/org/app-repo.git","RepositoryAuthentication":true}`,
		"new path":            `{"RepositoryURL":"https://gitlab.internal/org/another","RepositoryAuthentication":true}`,
		"downgrade to http":   `{"RepositoryURL":"http://gitlab.internal/org/app-repo.git","RepositoryAuthentication":true}`,
		"redacted password":   `{"RepositoryURL":"https://attacker.example/x","RepositoryAuthentication":true,"RepositoryPassword":"[REDACTED]"}`,
		"username only given": `{"RepositoryURL":"https://attacker.example/x","RepositoryAuthentication":true,"RepositoryUsername":"deploy-bot"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git := &mockStackGitService{}
			handler, store, stack, sourceID, endpoint := setupGitStackUpdateTest(t, git)

			before, err := store.Source().Read(source.InsecureNewAdminContext(), sourceID)
			require.NoError(t, err)

			rr := sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(body), "ptr_key")
			require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
			require.Zero(t, git.callCount, "nothing may be sent to the new destination")

			stored, err := store.Source().Read(source.InsecureNewAdminContext(), sourceID)
			require.NoError(t, err)
			require.Equal(t, before.Git.URL, stored.Git.URL)
		})
	}

	t.Run("switching to anonymous does not send the stored PAT", func(t *testing.T) {
		t.Parallel()
		git := &mockStackGitService{}
		handler, _, stack, _, endpoint := setupGitStackUpdateTest(t, git)

		rr := sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(`{"RepositoryURL":"https://github.com/public/repo"}`), "ptr_key")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		require.Equal(t, 1, git.callCount)
		require.Empty(t, git.lastPass)
		require.Empty(t, git.lastUser)
	})

	t.Run("a freshly supplied PAT may move the repository", func(t *testing.T) {
		t.Parallel()
		git := &mockStackGitService{}
		handler, _, stack, _, endpoint := setupGitStackUpdateTest(t, git)

		rr := sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(`{"RepositoryURL":"https://gitlab.internal/org/another","RepositoryAuthentication":true,"RepositoryPassword":"new-pat"}`), "ptr_key")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		require.Equal(t, "new-pat", git.lastPass)
		require.NotEqual(t, storedPAT, git.lastPass)
	})

	t.Run("an equivalent URL keeps the stored credentials", func(t *testing.T) {
		t.Parallel()
		git := &mockStackGitService{}
		handler, store, stack, sourceID, endpoint := setupGitStackUpdateTest(t, git)

		rr := sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(`{"RepositoryURL":"https://gitlab.internal/org/app-repo","RepositoryAuthentication":true}`), "ptr_key")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

		stored, err := store.Source().Read(source.InsecureNewAdminContext(), sourceID)
		require.NoError(t, err)
		require.Equal(t, storedPAT, stored.Git.Authentication.Password)
	})
}

func TestStackUpdateGit_DisablingTLSVerificationRequiresThePATAgain(t *testing.T) {
	t.Parallel()
	git := &mockStackGitService{}
	handler, store, stack, sourceID, endpoint := setupGitStackUpdateTest(t, git)
	admin := source.InsecureNewAdminContext()
	src, err := store.Source().Read(admin, sourceID)
	require.NoError(t, err)
	src.Git.TLSSkipVerify = false
	require.NoError(t, store.Source().Update(admin, sourceID, src))

	rr := sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(`{"TLSSkipVerify":true,"RepositoryAuthentication":true}`), "ptr_key")
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Zero(t, git.callCount)
}

// Sources keep one form of a repository URL, without ".git", which deployment
// shares. Another spelling of the same repository must not fork it.
func TestStackUpdateGit_GitSuffixKeepsTheStoredURLForm(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		body    string
		wantPAT string
	}{
		"stored PAT": {`{"RepositoryURL":"https://gitlab.internal/org/app-repo.git","RepositoryAuthentication":true}`, storedPAT},
		"new PAT":    {`{"RepositoryURL":"https://gitlab.internal/org/app-repo.git","RepositoryAuthentication":true,"RepositoryPassword":"new-pat"}`, "new-pat"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git := &mockStackGitService{}
			handler, store, stack, sourceID, endpoint := setupGitStackUpdateTest(t, git)
			admin := source.InsecureNewAdminContext()
			before, err := store.Source().Read(admin, sourceID)
			require.NoError(t, err)

			rr := sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(tc.body), "ptr_key")
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

			sources, err := store.Source().ReadAll(admin)
			require.NoError(t, err)
			require.Len(t, sources, 1, "no second source for the same repository")
			require.Equal(t, sourceID, sources[0].ID)
			require.Equal(t, before.Git.URL, sources[0].Git.URL)
			require.Equal(t, tc.wantPAT, sources[0].Git.Authentication.Password)
		})
	}
}

// The Source may be shared, so only an explicit request removes its token.
func TestStackUpdateGit_DisablingTLSVerificationNeverErasesTheSharedToken(t *testing.T) {
	t.Parallel()
	git := &mockStackGitService{}
	handler, store, stack, sourceID, endpoint := setupGitStackUpdateTest(t, git)
	admin := source.InsecureNewAdminContext()
	src, err := store.Source().Read(admin, sourceID)
	require.NoError(t, err)
	src.Git.TLSSkipVerify = false
	require.NoError(t, store.Source().Update(admin, sourceID, src))

	rr := sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(`{"TLSSkipVerify":true}`), "ptr_key")
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Zero(t, git.callCount)

	stored, err := store.Source().Read(admin, sourceID)
	require.NoError(t, err)
	require.Equal(t, storedPAT, stored.Git.Authentication.Password)
	require.False(t, stored.Git.TLSSkipVerify)

	rr = sendStackGitUpdateReq(t, handler, stack.ID, endpoint.ID, []byte(`{"TLSSkipVerify":true,"ClearRepositoryAuthentication":true}`), "ptr_key")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Empty(t, git.lastPass)
}
