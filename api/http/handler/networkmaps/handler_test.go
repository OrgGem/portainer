package networkmaps

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
)

// Requests below supply the authenticated context directly. Exercise the
// production endpoint authorization checks and the actual Bolt transactions.
type authenticated struct{ security.BouncerService }

func (authenticated) AdminAccess(h http.Handler) http.Handler { return h }

func setup(t *testing.T) (*Handler, *datastore.Store) {
	t.Helper()
	_, db := datastore.MustNewTestStore(t, true, true)
	for _, ep := range []portainer.Endpoint{
		{ID: 1, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"},
		{ID: 2, Type: portainer.AgentOnDockerEnvironment, Status: portainer.EndpointStatusDown},
		{ID: 3, Type: portainer.EdgeAgentOnDockerEnvironment},
		{ID: 4, Type: portainer.DockerEnvironment, ContainerEngine: portainer.ContainerEnginePodman},
	} {
		require.NoError(t, db.Endpoint().Create(&ep))
	}
	return NewHandler(authenticated{security.NewRequestBouncer(t.Context(), db, nil, nil)}, db.Connection()), db
}

type actor struct {
	id    portainer.UserID
	scope portainer.EndpointID
	role  portainer.UserRole
}

func (a actor) call(h *Handler, method, path, data string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/network-maps"+path, strings.NewReader(data))
	token := &portainer.TokenData{ID: a.id, Role: portainer.AdministratorRole}
	r = r.WithContext(security.StoreTokenData(r, token))
	r = r.WithContext(security.StoreScopedTokenData(r.Context(), &portainer.ScopedTokenData{TokenData: token, EndpointID: a.scope}))
	r = r.WithContext(security.StoreRestrictedRequestContext(r, &security.RestrictedRequestContext{
		IsAdmin: true, UserID: a.id, User: &portainer.User{ID: a.id, Role: a.role},
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func (a actor) check(t *testing.T, h *Handler, method, path, data string, status int) string {
	t.Helper()
	w := a.call(h, method, path, data)
	require.Equal(t, status, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	return w.Body.String()
}

func write(rev int, access, ids string) string {
	return fmt.Sprintf(`{"revision":%d,"access":"%s","body":{"version":1,"name":"Lab","environmentIds":[%s],"devices":[{"id":"wan","kind":"router","name":"WAN","parentId":"","note":"private note","ports":[]}],"links":[],"positions":{}}}`, rev, access, ids)
}

func TestSharing(t *testing.T) {
	h, _ := setup(t)
	owner := actor{11, portainer.UnscopedToken, portainer.AdministratorRole}
	other := actor{21, portainer.UnscopedToken, portainer.AdministratorRole}
	data := owner.check(t, h, "POST", "", write(0, "private", "1,2"), 200)
	var saved Diagram
	require.NoError(t, json.Unmarshal([]byte(data), &saved))
	require.NotEmpty(t, saved.ID)
	require.Positive(t, saved.UpdatedAt)
	require.Equal(t, owner.id, saved.OwnerID)
	require.Equal(t, 1, saved.Revision)
	path := "/" + saved.ID
	require.JSONEq(t, data, owner.check(t, h, "GET", path, "", 200))
	require.JSONEq(t, "[]", other.check(t, h, "GET", "", "", 200))
	other.check(t, h, "GET", path, "", 404)
	other.check(t, h, "PUT", path, write(1, "edit", "1,2"), 404)
	owner.check(t, h, "PUT", path, write(1, "view", "1,2"), 200)
	require.Contains(t, other.check(t, h, "GET", path, "", 200), "private note")
	summaries := other.check(t, h, "GET", "", "", 200)
	require.Contains(t, summaries, `"name":"Lab"`)
	require.NotContains(t, summaries, "private note")
	require.NotContains(t, summaries, "devices")
	other.check(t, h, "PUT", path, write(2, "view", "1,2"), 403)
	owner.check(t, h, "PUT", path, write(2, "edit", "1,2"), 200)
	other.check(t, h, "PUT", path, write(3, "private", "1,2"), 403)
	other.check(t, h, "PUT", path, write(3, "edit", "1"), 403)
	other.check(t, h, "DELETE", path+"?revision=3", "", 403)
	data = other.check(t, h, "PUT", path, write(3, "edit", "1,2"), 200)
	require.NoError(t, json.Unmarshal([]byte(data), &saved))
	require.Equal(t, 4, saved.Revision)
	require.Equal(t, owner.id, saved.OwnerID)
	owner.check(t, h, "DELETE", path+"?revision=3", "", 409)
	owner.check(t, h, "DELETE", path, "", 400)
	owner.check(t, h, "DELETE", path+"?revision=4&revision=5", "", 400)
	owner.check(t, h, "DELETE", path+"?revision=4", "", 204)
	owner.check(t, h, "GET", path, "", 404)
}

func TestReauthorizeScope(t *testing.T) {
	h, db := setup(t)
	owner := actor{11, portainer.UnscopedToken, portainer.AdministratorRole}
	other := actor{21, portainer.UnscopedToken, portainer.AdministratorRole}
	scoped := actor{11, 1, portainer.AdministratorRole}
	demoted := actor{11, portainer.UnscopedToken, portainer.StandardUserRole}
	demoted.check(t, h, "GET", "", "", 403)
	for _, ids := range []string{"2", "1,2", "3", "4", "8"} {
		scoped.check(t, h, "POST", "", write(0, "private", ids), 403)
	}
	var saved Diagram
	require.NoError(t, json.Unmarshal([]byte(owner.check(t, h, "POST", "", write(0, "edit", "1,2"), 200)), &saved))
	path := "/" + saved.ID
	scoped.check(t, h, "GET", path, "", 404)
	require.JSONEq(t, "[]", scoped.check(t, h, "GET", "", "", 200))
	scoped.check(t, h, "PUT", path, write(1, "edit", "1"), 404)
	scoped.check(t, h, "DELETE", path+"?revision=1", "", 404)

	// Deleting a referenced environment hides the diagram from collaborators and
	// endpoint-scoped tokens, while allowing the unscoped owner to inspect,
	// repair (by dropping the deleted environment), or delete it.
	require.NoError(t, db.Endpoint().DeleteEndpoint(2))
	require.JSONEq(t, "[]", other.check(t, h, "GET", "", "", 200))
	other.check(t, h, "GET", path, "", 404)
	other.check(t, h, "PUT", path, write(1, "edit", "1"), 404)
	other.check(t, h, "DELETE", path+"?revision=1", "", 404)
	require.JSONEq(t, "[]", scoped.check(t, h, "GET", "", "", 200))
	scoped.check(t, h, "GET", path, "", 404)
	scoped.check(t, h, "PUT", path, write(1, "edit", "1"), 404)
	scoped.check(t, h, "DELETE", path+"?revision=1", "", 404)

	require.Contains(t, owner.check(t, h, "GET", "", "", 200), saved.ID)
	owner.check(t, h, "GET", path, "", 200)
	owner.check(t, h, "PUT", path, write(1, "edit", "1,2"), 403)
	owner.check(t, h, "PUT", path, write(1, "edit", "1"), 200)
	// Once repaired, collaborators can read the diagram again.
	other.check(t, h, "GET", path, "", 200)
}

func TestOwnerCanDeleteFullyOrphanedDiagram(t *testing.T) {
	h, db := setup(t)
	owner := actor{11, portainer.UnscopedToken, portainer.AdministratorRole}
	other := actor{21, portainer.UnscopedToken, portainer.AdministratorRole}
	scoped := actor{11, 1, portainer.AdministratorRole}

	var saved Diagram
	require.NoError(t, json.Unmarshal([]byte(owner.check(t, h, "POST", "", write(0, "view", "2"), 200)), &saved))
	path := "/" + saved.ID

	require.NoError(t, db.Endpoint().DeleteEndpoint(2))
	require.JSONEq(t, "[]", other.check(t, h, "GET", "", "", 200))
	other.check(t, h, "GET", path, "", 404)
	require.JSONEq(t, "[]", scoped.check(t, h, "GET", "", "", 200))
	scoped.check(t, h, "GET", path, "", 404)

	require.Contains(t, owner.check(t, h, "GET", "", "", 200), saved.ID)
	owner.check(t, h, "GET", path, "", 200)
	owner.check(t, h, "DELETE", path+"?revision=1", "", 204)
	owner.check(t, h, "GET", path, "", 404)
}

func TestConcurrentSave(t *testing.T) {
	h, _ := setup(t)
	owner := actor{11, portainer.UnscopedToken, portainer.AdministratorRole}
	var saved Diagram
	require.NoError(t, json.Unmarshal([]byte(owner.check(t, h, "POST", "", write(0, "private", "1"), 200)), &saved))
	results := make(chan int, 2)
	for _, access := range []string{"edit", "view"} {
		go func() { results <- owner.call(h, "PUT", "/"+saved.ID, write(1, access, "1")).Code }()
	}
	require.ElementsMatch(t, []int{200, 409}, []int{<-results, <-results})
}

func TestInvalidWrite(t *testing.T) {
	h, _ := setup(t)
	owner := actor{11, portainer.UnscopedToken, portainer.AdministratorRole}
	valid := write(0, "private", "1")
	for _, data := range []string{write(1, "view", "1"), write(0, "public", "1"), valid + "{}", strings.Replace(valid, `"version":1`, `"version":2`, 1), strings.Replace(valid, `"access":`, `"ownerId":2,"access":`, 1)} {
		owner.check(t, h, "POST", "", data, 400)
	}
	owner.check(t, h, "POST", "", strings.Repeat(" ", 512<<10)+valid, 413)
	require.JSONEq(t, "[]", owner.check(t, h, "GET", "", "", 200))
}

func TestDiagramSurvivesRestartAndPermissionChanges(t *testing.T) {
	h, db := setup(t)
	owner := actor{11, portainer.UnscopedToken, portainer.AdministratorRole}
	scoped := actor{21, 1, portainer.AdministratorRole}
	data := owner.check(t, h, "POST", "", write(0, "view", "1"), 200)
	var saved Diagram
	require.NoError(t, json.Unmarshal([]byte(data), &saved))
	path := "/" + saved.ID
	require.NoError(t, db.Close())
	_, err := db.Open()
	require.NoError(t, err)
	require.JSONEq(t, data, scoped.check(t, h, "GET", path, "", 200))
	owner.check(t, h, "PUT", path, write(1, "view", "1,2"), 200)
	scoped.check(t, h, "GET", path, "", 404)
	owner.check(t, h, "PUT", path, write(2, "private", "1"), 200)
	scoped.check(t, h, "GET", path, "", 404)
}
