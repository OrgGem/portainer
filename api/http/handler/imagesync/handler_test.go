package imagesync

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/imagesyncjobs"

	"github.com/stretchr/testify/require"
)

type authenticated struct{ security.BouncerService }

func (authenticated) AdminAccess(h http.Handler) http.Handler { return h }

func TestOnlyAdministratorsAndOnlySupportedHosts(t *testing.T) {
	_, db := datastore.MustNewTestStore(t, true, true)
	for _, ep := range []portainer.Endpoint{
		{ID: 1, Name: "local", Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"},
		{ID: 2, Name: "edge", Type: portainer.EdgeAgentOnDockerEnvironment},
		{ID: 3, Name: "tcp", Type: portainer.DockerEnvironment, URL: "tcp://10.0.0.1:2375"},
	} {
		require.NoError(t, db.Endpoint().Create(&ep))
	}
	jobs, err := imagesyncjobs.NewService(db, imagesyncjobs.NewConnector(nil))
	require.NoError(t, err)
	h := NewHandler(authenticated{security.NewRequestBouncer(context.Background(), db, nil, nil)}, jobs)

	call := func(role portainer.UserRole, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/image_sync"+path, strings.NewReader(body))
		r = r.WithContext(security.StoreRestrictedRequestContext(r, &security.RestrictedRequestContext{
			IsAdmin: role == portainer.AdministratorRole, UserID: 1, User: &portainer.User{ID: 1, Role: role},
		}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	request := `{"SourceEndpointID":1,"TargetEndpointIDs":[2],"Images":[{"ID":"sha256:a","Tags":["a:1"]}]}`
	for _, route := range [][2]string{
		{http.MethodPost, "/plan"}, {http.MethodGet, "/jobs"}, {http.MethodPost, "/jobs"}, {http.MethodPost, "/jobs/x/cancel"},
	} {
		require.Equal(t, http.StatusForbidden, call(portainer.StandardUserRole, route[0], route[1], request).Code, route)
	}

	w := call(portainer.AdministratorRole, http.MethodGet, "/jobs", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, "[]", w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, http.StatusConflict, call(portainer.AdministratorRole, http.MethodPost, "/jobs/x/cancel", "").Code)

	for _, target := range []string{"2", "3"} {
		w = call(portainer.AdministratorRole, http.MethodPost, "/plan",
			`{"SourceEndpointID":1,"TargetEndpointIDs":[`+target+`],"Images":[{"ID":"sha256:a","Tags":["a:1"]}]}`)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Contains(t, w.Body.String(), "not a Docker host")
	}
}
