package source_test

import (
	"encoding/json"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/database"
	"github.com/portainer/portainer/api/dataservices/source"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/gitops/credentials"
	"github.com/stretchr/testify/require"
)

func TestSavedCredentialRequiresIndependentSourceAndBindingGrants(t *testing.T) {
	t.Setenv("PORTAINER_GIT_CREDENTIAL_KEY_FILE", "")
	conn, err := database.NewDatabase("boltdb", t.TempDir(), nil, false)
	require.NoError(t, err)
	require.NoError(t, conn.Open())
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	svc, err := source.NewService(conn)
	require.NoError(t, err)
	store := credentials.New(conn)
	admin := source.InsecureNewAdminContext()
	user := source.NewUserContext(&portainer.User{ID: 2, Role: portainer.StandardUserRole}, nil)
	c := &credentials.Credential{Name: "deploy", Username: "reader", ServerURL: "https://git.example.test", Provider: "gitlab", Scopes: []string{"team"}}
	require.NoError(t, conn.UpdateTx(func(tx portainer.Transaction) error { return store.Save(tx, c, "sample-password") }))
	const repo = "https://git.example.test/team/app"
	const other = "https://git.example.test/team/other"
	build := func(url string) *portainer.Source {
		return &portainer.Source{Type: portainer.SourceTypeGit, Git: &gittypes.GitSource{URL: url, Authentication: &gittypes.GitAuthentication{GitCredentialID: c.ID}}}
	}
	s := build(repo)
	require.ErrorIs(t, svc.Create(user, s), source.ErrCredentialAccess)
	require.NoError(t, svc.Create(admin, s))
	_, err = svc.FindOrCreateGitSource(user, build(repo))
	require.ErrorIs(t, err, source.ErrNotEnoughPermission)
	s.AdministratorsOnly = false
	s.UserAccesses = []portainer.UserID{user.ID()}
	s.OwnerID = user.ID()
	require.NoError(t, svc.Update(admin, s.ID, s))
	view, err := svc.Read(user, s.ID)
	require.NoError(t, err)
	auth := view.Git.Authentication
	require.Empty(t, auth.Password)
	_, password, err := gittypes.ResolveCredentials(auth, repo+".git", false)
	require.NoError(t, err)
	require.Equal(t, "sample-password", password)
	for _, url := range []string{other, "https://git.example.test/no-access/app", "https://someone@git.example.test/team/app"} {
		_, _, err := gittypes.ResolveCredentials(auth, url, false)
		require.Error(t, err)
	}
	_, _, err = gittypes.ResolveCredentials(auth, repo, true)
	require.Error(t, err)
	_, _, err = gittypes.ResolveCredentials(gittypes.SanitizeGitSource(view.Git).Authentication, repo, false)
	require.Error(t, err)
	body, err := json.Marshal(auth)
	require.NoError(t, err)
	require.NotContains(t, string(body), "sample-password")
	var roundTrip gittypes.GitAuthentication
	require.NoError(t, json.Unmarshal(body, &roundTrip))
	_, _, err = gittypes.ResolveCredentials(&roundTrip, repo, false)
	require.Error(t, err)
	view.Name = "new name"
	require.NoError(t, svc.Update(user, view.ID, view))
	view.Git.URL = other
	require.ErrorIs(t, svc.Update(user, view.ID, view), source.ErrCredentialAccess)
	c.UserAccesses = []portainer.UserID{user.ID()}
	require.NoError(t, conn.UpdateTx(func(tx portainer.Transaction) error { return store.Save(tx, c, "") }))
	require.NoError(t, svc.Update(user, view.ID, view))
	require.ErrorIs(t, svc.Create(user, build("https://git.example.test/team/other.git")), source.ErrDuplicateSource)
	require.NoError(t, svc.Create(user, &portainer.Source{Type: portainer.SourceTypeGit, Git: &gittypes.GitSource{URL: other}}))
}
