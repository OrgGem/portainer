package docker

import (
	"bytes"
	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestManagedBuilderProtectsWritesWithoutBlockingApplicationOperations(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	marker := &container.Config{Env: []string{"PORTAINER_MANAGED_COMPOSE_BUILDER=1"}}
	routes := RoutesDefinition{
		{"GET", "/containers/short/json"}:    container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "canonical", Name: "/renamed"}, Config: marker},
		{"GET", "/containers/app/json"}:      container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "app", Name: "/app"}, Config: &container.Config{}},
		{"POST", "/containers/app/update"}:   struct{}{},
		{"POST", "/containers/short/update"}: struct{}{},
		{"GET", "/containers/short/stats"}:   struct{}{},
	}
	srv, version := mockDockerAPIServer(t, routes)
	defer srv.Close()
	ep := &portainer.Endpoint{ID: 1, URL: srv.URL, Type: portainer.DockerEnvironment, UserAccessPolicies: portainer.UserAccessPolicies{7: {StandaloneRole: portainer.StandaloneOperator}}}
	require.NoError(t, ds.Endpoint().Create(ep))
	transport := &Transport{endpoint: ep, dataStore: ds, HTTPTransport: &http.Transport{}}
	for _, tc := range []struct {
		method, path, id string
		admin            bool
		status           int
	}{
		{"POST", "/containers/short/update", "short", false, 403},
		{"POST", "/containers/short/exec", "short", false, 403},
		{"POST", "/exec/existing/start", "short", false, 403},
		{"DELETE", "/containers/short", "short", false, 403},
		{"GET", "/containers/short/attach/ws", "short", false, 403},
		{"POST", "/containers/app/update", "app", false, 200},
		{"GET", "/containers/short/stats", "short", false, 200},
		{"POST", "/containers/short/update", "short", true, 200},
	} {
		t.Run(tc.method+tc.path+http.StatusText(tc.status), func(t *testing.T) {
			role := portainer.StandardUserRole
			if tc.admin {
				role = portainer.AdministratorRole
			}
			req := httptest.NewRequest(tc.method, srv.URL+"/v"+version+tc.path, nil)
			req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 7, Role: role}))
			resp, err := transport.restrictedResourceOperation(req, tc.id, tc.id, portainer.ContainerResourceControl, false)
			require.NoError(t, err)
			require.Equal(t, tc.status, resp.StatusCode)
			resp.Body.Close()
		})
	}
}

func TestManagedLogCollectorProtectsContainerAndVolumes(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	collector := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "vec", Name: "/portainer-vector"},
		Config:            &container.Config{Labels: map[string]string{"io.portainer.log-export.environment": "1"}},
	}
	routes := RoutesDefinition{
		{"GET", "/containers/vec/json"}:              collector,
		{"POST", "/containers/vec/exec"}:             struct{}{},
		{"POST", "/containers/vec/kill"}:             struct{}{},
		{"GET", "/containers/vec/archive"}:           struct{}{},
		{"GET", "/containers/vec/stats"}:             struct{}{},
		{"DELETE", "/volumes/portainer-vector-1"}:    struct{}{},
		{"GET", "/v2/browse/get"}:                    struct{}{},
		{"POST", "/v2/browse/put"}:                   struct{}{},
		{"DELETE", "/volumes/app-data"}:              struct{}{},
	}
	srv, version := mockDockerAPIServer(t, routes)
	defer srv.Close()
	ep := &portainer.Endpoint{
		ID:   1,
		URL:  srv.URL,
		Type: portainer.DockerEnvironment,
		UserAccessPolicies: portainer.UserAccessPolicies{
			7: {StandaloneRole: portainer.StandaloneOperator},
			8: {StandaloneRole: portainer.StandaloneEnvironmentAdmin},
		},
	}
	require.NoError(t, ds.Endpoint().Create(ep))
	transport := &Transport{endpoint: ep, dataStore: ds, HTTPTransport: &http.Transport{}}
	for _, tc := range []struct {
		name, method, path, id string
		kind                   portainer.ResourceControlType
		userID                 portainer.UserID
		role                   portainer.UserRole
		status                 int
	}{
		{"operator exec collector denied", "POST", "/containers/vec/exec", "vec", portainer.ContainerResourceControl, 7, portainer.StandardUserRole, 403},
		{"operator kill collector denied", "POST", "/containers/vec/kill", "vec", portainer.ContainerResourceControl, 7, portainer.StandardUserRole, 403},
		{"env admin archive collector denied", "GET", "/containers/vec/archive", "vec", portainer.ContainerResourceControl, 8, portainer.StandardUserRole, 403},
		{"operator stats collector allowed", "GET", "/containers/vec/stats", "vec", portainer.ContainerResourceControl, 7, portainer.StandardUserRole, 200},
		{"global admin exec collector allowed", "POST", "/containers/vec/exec", "vec", portainer.ContainerResourceControl, 1, portainer.AdministratorRole, 200},
		{"env admin browse collector volume denied", "GET", "/v2/browse/get", "portainer-vector-1-config", portainer.VolumeResourceControl, 8, portainer.StandardUserRole, 403},
		{"env admin write collector volume denied", "POST", "/v2/browse/put", "portainer-vector-1-config", portainer.VolumeResourceControl, 8, portainer.StandardUserRole, 403},
		{"env admin delete collector volume denied", "DELETE", "/volumes/portainer-vector-1", "portainer-vector-1", portainer.VolumeResourceControl, 8, portainer.StandardUserRole, 403},
		{"env admin delete app volume allowed", "DELETE", "/volumes/app-data", "app-data", portainer.VolumeResourceControl, 8, portainer.StandardUserRole, 200},
		{"global admin delete collector volume allowed", "DELETE", "/volumes/portainer-vector-1", "portainer-vector-1", portainer.VolumeResourceControl, 1, portainer.AdministratorRole, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := srv.URL + "/v" + version + tc.path
			if tc.path == "/v2/browse/get" || tc.path == "/v2/browse/put" {
				url = srv.URL + tc.path + "?volumeID=" + tc.id
			}
			req := httptest.NewRequest(tc.method, url, nil)
			req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: tc.userID, Role: tc.role}))
			resp, err := transport.restrictedResourceOperation(req, tc.id, tc.id, tc.kind, false)
			require.NoError(t, err)
			require.Equal(t, tc.status, resp.StatusCode)
			resp.Body.Close()
		})
	}
}

func TestManagedLogSyncProtectedFromVolumesFromAndPrune(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	logsyncContainer := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "sync1", Name: "/portainer-logsync-1-abc"},
		Config:            &container.Config{Labels: map[string]string{"io.portainer.log-sync.rule": "abc"}},
		Mounts:            []container.MountPoint{{Name: "portainer-vector-1"}},
	}
	appContainer := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "app1", Name: "/app"},
		Config:            &container.Config{},
	}
	stoppedList := []container.Summary{
		{ID: "sync1", Names: []string{"/portainer-logsync-1-abc"}, State: "exited", Labels: map[string]string{"io.portainer.log-sync.rule": "abc"}},
	}
	routes := RoutesDefinition{
		{"GET", "/containers/sync1/json"}: logsyncContainer,
		{"GET", "/containers/app1/json"}:  appContainer,
		{"POST", "/containers/create"}:    map[string]string{"Id": "new1"},
		{"GET", "/containers/json"}:       stoppedList,
		{"POST", "/containers/prune"}:     struct{}{},
	}
	srv, version := mockDockerAPIServer(t, routes)
	defer srv.Close()
	ep := &portainer.Endpoint{
		ID:   1,
		URL:  srv.URL,
		Type: portainer.DockerEnvironment,
		UserAccessPolicies: portainer.UserAccessPolicies{
			8: {StandaloneRole: portainer.StandaloneEnvironmentAdmin},
		},
	}
	require.NoError(t, ds.Endpoint().Create(ep))
	transport := &Transport{endpoint: ep, dataStore: ds, HTTPTransport: &http.Transport{}}

	// StandaloneEnvironmentAdmin cannot mount VolumesFrom a logsync worker.
	createBody := []byte(`{"Image":"alpine","HostConfig":{"VolumesFrom":["sync1:ro"]}}`)
	req := httptest.NewRequest(http.MethodPost, srv.URL+"/v"+version+"/containers/create", bytes.NewReader(createBody))
	req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 8, Role: portainer.StandardUserRole}))
	resp, err := transport.decorateContainerCreationOperation(req, containerObjectIdentifier, portainer.ContainerResourceControl)
	require.ErrorIs(t, err, ErrBindMountsForbidden)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Global admin is still allowed.
	req = httptest.NewRequest(http.MethodPost, srv.URL+"/v"+version+"/containers/create", bytes.NewReader(createBody))
	req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 1, Role: portainer.AdministratorRole}))
	resp, err = transport.decorateContainerCreationOperation(req, containerObjectIdentifier, portainer.ContainerResourceControl)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()

	// StandaloneEnvironmentAdmin cannot prune when a stopped logsync worker exists.
	req = httptest.NewRequest(http.MethodPost, srv.URL+"/v"+version+"/containers/prune", nil)
	req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 8, Role: portainer.StandardUserRole}))
	resp, err = transport.pruneContainersOperation(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp.Body.Close()

	// Global admin can still prune.
	req = httptest.NewRequest(http.MethodPost, srv.URL+"/v"+version+"/containers/prune", nil)
	req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 1, Role: portainer.AdministratorRole}))
	resp, err = transport.pruneContainersOperation(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()
}
