package docker

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/volume"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestExternalCollectorRestrictedOperations(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	inspect := func(id string, mounts ...container.MountPoint) container.InspectResponse {
		return container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: id}, Config: &container.Config{}, Mounts: mounts}
	}
	srv, version := mockDockerAPIServer(t, RoutesDefinition{
		{"GET", "/containers/vector/json"}:        inspect("full-id"),
		{"GET", "/containers/full-id/json"}:       inspect("full-id"),
		{"GET", "/containers/agent/json"}:         inspect("agent-id", container.MountPoint{Name: "shared-config"}),
		{"GET", "/containers/app/json"}:           inspect("app-id", container.MountPoint{Source: "/srv/logs2"}),
		{"GET", "/containers/json"}:               []container.Summary{{ID: "full-id", State: "exited"}},
		{"GET", "/exec/exec-vector/json"}:         container.ExecInspect{ExecID: "exec-vector", ContainerID: "full-id"},
		{"GET", "/exec/exec-app/json"}:            container.ExecInspect{ExecID: "exec-app", ContainerID: "app"},
		{"GET", "/volumes/bind-alias"}:            volume.Volume{Name: "bind-alias", Driver: "local", Options: map[string]string{"device": "/srv/logs", "o": "bind"}},
		{"GET", "/volumes/app-data"}:              volume.Volume{Name: "app-data", Driver: "local"},
		{"POST", "/containers/vector/kill"}:       struct{}{},
		{"GET", "/containers/vector/stats"}:       struct{}{},
		{"POST", "/containers/app/start"}:         struct{}{},
		{"POST", "/networks/net-1/disconnect"}:    struct{}{},
		{"GET", "/v2/browse/get"}:                 struct{}{},
	})
	defer srv.Close()
	ep := &portainer.Endpoint{ID: 1, URL: srv.URL, Type: portainer.DockerEnvironment, UserAccessPolicies: portainer.UserAccessPolicies{8: {StandaloneRole: portainer.StandaloneEnvironmentAdmin}}}
	require.NoError(t, ds.Endpoint().Create(ep))
	reg := logexport.CollectorRegistration{ContainerID: "full-id", External: &logexport.ExternalCollector{
		Config:  logexport.ExternalMount{Type: "volume", Source: "shared-config"},
		Data:    logexport.ExternalMount{Type: "volume", Source: "queue"},
		Exports: logexport.ExternalMount{Type: "bind", Source: "/srv/logs"},
	}}
	require.NoError(t, ds.Connection().UpdateObject(logexport.Bucket, portainer.LogCollectorKey(ep.ID), &reg))
	transport := &Transport{endpoint: ep, dataStore: ds, HTTPTransport: &http.Transport{}}
	request := func(method, path, body string, role portainer.UserRole) *http.Request {
		req := httptest.NewRequest(method, srv.URL+"/v"+version+path, strings.NewReader(body))
		return req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 8, Role: role}))
	}
	check := func(method, path, id string, role portainer.UserRole, want int) {
		t.Helper()
		kind := portainer.ContainerResourceControl
		if !strings.HasPrefix(path, "/containers/") {
			kind = portainer.VolumeResourceControl
		}
		resp, err := transport.restrictedResourceOperation(request(method, path, "", role), id, id, kind, kind == portainer.VolumeResourceControl)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, want, resp.StatusCode, path)
	}
	check("POST", "/containers/vector/kill", "vector", portainer.StandardUserRole, 403)
	check("POST", "/containers/agent/exec", "agent", portainer.StandardUserRole, 403)
	check("GET", "/containers/vector/stats", "vector", portainer.StandardUserRole, 200)
	check("POST", "/containers/app/start", "app", portainer.StandardUserRole, 200)
	check("DELETE", "/volumes/queue", "queue", portainer.StandardUserRole, 403)
	for _, path := range []string{"/v1/browse/shared-config/get", "/v2/browse/get", "/browse/get"} {
		check("GET", path, "shared-config", portainer.StandardUserRole, 403)
	}
	check("GET", "/v2/browse/get", "shared-config", portainer.AdministratorRole, 200)
	check("POST", "/containers/vector/kill", "vector", portainer.AdministratorRole, 200)
	for _, host := range []string{
		`"Binds":["shared-config:/config:ro"]`,
		`"Binds":["/srv:/app"]`,
		`"Binds":["/var/run/docker.sock:/var/run/docker.sock"]`,
		`"Binds":["/var/lib/docker/volumes:/volumes"]`,
		`"Binds":["bind-alias:/leak"]`,
		`"Mounts":[{"Type":"volume","Source":"queue","Target":"/data"}]`,
		`"Mounts":[{"Type":"bind","Source":"/srv/logs/archive","Target":"/data"}]`,
		`"Mounts":[{"Type":"bind","Source":"/","Target":"/host"}]`,
		`"VolumesFrom":["agent:ro"]`,
		`"NetworkMode":"container:vector"`,
		`"PidMode":"container:vector"`,
		`"IpcMode":"container:agent"`,
		`"UTSMode":"container:vector"`,
		`"Mounts":[{"Type":"volume","VolumeOptions":{"DriverConfig":{"Options":{"device":"/srv/logs"}}}}]`,
	} {
		req := request("POST", "/containers/create", `{"HostConfig":{`+host+`}}`, portainer.StandardUserRole)
		resp, err := transport.decorateContainerCreationOperation(req, containerObjectIdentifier, portainer.ContainerResourceControl)
		require.ErrorIs(t, err, ErrBindMountsForbidden, host)
		require.Equal(t, http.StatusForbidden, resp.StatusCode)
		resp.Body.Close()
	}
	for _, tc := range []struct {
		host string
		want error
	}{
		{`"Privileged":true`, ErrPrivilegedModeForbidden},
		{`"PidMode":"host"`, ErrPIDHostNamespaceForbidden},
	} {
		req := request("POST", "/containers/create", `{"HostConfig":{`+tc.host+`}}`, portainer.StandardUserRole)
		resp, err := transport.decorateContainerCreationOperation(req, containerObjectIdentifier, portainer.ContainerResourceControl)
		require.ErrorIs(t, err, tc.want, tc.host)
		require.Equal(t, http.StatusForbidden, resp.StatusCode)
		resp.Body.Close()
	}
	// WebSocket attach and exec authorization must also protect collector containers.
	id, err := transport.ResolveAccessibleContainerID(request("GET", "/websocket/attach", "", portainer.StandardUserRole), "", "vector")
	require.NoError(t, err)
	require.Empty(t, id)
	id, err = transport.ResolveAccessibleContainerID(request("GET", "/websocket/attach", "", portainer.AdministratorRole), "", "vector")
	require.NoError(t, err)
	require.Equal(t, "full-id", id)
	allowed, err := transport.CanAccessExecContainer(request("GET", "/websocket/exec", "", portainer.StandardUserRole), "", "exec-vector")
	require.NoError(t, err)
	require.False(t, allowed)
	allowed, err = transport.CanAccessExecContainer(request("GET", "/websocket/exec", "", portainer.AdministratorRole), "", "exec-vector")
	require.NoError(t, err)
	require.True(t, allowed)
	allowed, err = transport.CanAccessExecContainer(request("GET", "/websocket/exec", "", portainer.StandardUserRole), "", "exec-app")
	require.NoError(t, err)
	require.True(t, allowed)

	// Pre-existing named volume pointing to a protected bind path must be blocked from browse/delete.
	check("GET", "/v2/browse/get", "bind-alias", portainer.StandardUserRole, 403)
	check("DELETE", "/volumes/bind-alias", "bind-alias", portainer.StandardUserRole, 403)

	// Disconnecting a protected collector container from a network must be denied for non-global-admins.
	netResp, err := transport.networkConnectionOperation(request("POST", "/networks/net-1/disconnect", `{"Container":"vector"}`, portainer.StandardUserRole), "net-1")
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, netResp.StatusCode)
	netResp.Body.Close()

	for _, body := range []string{
		`{"Name":"queue"}`,
		`{"Name":"portainer-vector-config"}`,
		`{"Name":"portainer-traffic-data"}`,
		`{"DriverOpts":{"device":"/srv/logs","o":"bind"}}`,
		`{"DriverOpts":{"device":"/var/lib/docker/volumes","o":"bind"}}`,
	} {
		req := request("POST", "/volumes/create", body, portainer.StandardUserRole)
		resp, err := transport.decorateVolumeResourceCreationOperation(req, portainer.VolumeResourceControl)
		require.ErrorIs(t, err, ErrBindMountsForbidden, body)
		require.Equal(t, http.StatusForbidden, resp.StatusCode)
		resp.Body.Close()
	}
	resp, err := transport.pruneContainersOperation(request("POST", "/containers/prune", "", portainer.StandardUserRole))
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp.Body.Close()

	require.NoError(t, ds.Connection().DeleteObject(logexport.Bucket, portainer.LogCollectorKey(ep.ID)))
	check("POST", "/containers/vector/kill", "vector", portainer.StandardUserRole, 200)
	// Managed collector volume names remain protected even when no external collector is registered.
	req := request("POST", "/volumes/create", `{"Name":"portainer-vector-test"}`, portainer.StandardUserRole)
	vResp, err := transport.decorateVolumeResourceCreationOperation(req, portainer.VolumeResourceControl)
	require.ErrorIs(t, err, ErrBindMountsForbidden)
	require.Equal(t, http.StatusForbidden, vResp.StatusCode)
	vResp.Body.Close()
}
