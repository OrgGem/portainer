package stacks

import (
	"net/http/httptest"
	"testing"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestCollectorScope(t *testing.T) {
	h, db, _, ep := managedFixture(t)
	h.DockerClientFactory = nil
	call := func(method, path string, admin bool, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(method, "/stacks/log-mappings"+path, "", admin))
		require.Equal(t, code, w.Code, w.Body.String())
		return w.Body.String()
	}
	const path = "/collector?environmentId=1"
	call("GET", path, true, 403)
	ep.URL = "tcp://host:9001"
	for _, typ := range []portainer.EndpointType{portainer.DockerEnvironment, portainer.EdgeAgentOnDockerEnvironment, portainer.AgentOnKubernetesEnvironment} {
		ep.Type = typ
		require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
		call("GET", path, true, 403)
		call("GET", "?environmentId=1&detail=1", true, 403)
	}
	ep.Type = portainer.AgentOnDockerEnvironment
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	call("GET", path, false, 403)
	call("POST", path+"&action=install&hostId=id", false, 403)
	call("POST", path+"&action=install", true, 400)
	call("POST", path+"&action=unknown&hostId=id", true, 400)
	call("POST", path+"&action=install&hostId=id", true, 409)
	require.Contains(t, call("GET", path, true, 200), "Cannot load collector registration")
	require.Contains(t, call("GET", "?environmentId=1&detail=1", true, 200), `"Agent":true`)
	call("GET", "/retention?environmentId=1", true, 403)

	reg := collectorRegistration{ContainerID: "registered", HostID: "host-id"}
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &reg))
	loaded, err := h.registration(ep.ID)
	require.NoError(t, err)
	require.Equal(t, reg, loaded)
	draft, err := logexport.Read(db, ep.ID)
	require.NoError(t, err)
	require.Empty(t, draft.Rules)
	require.NotContains(t, call("GET", "?environmentId=1&detail=1", true, 200), "host-id")
	other, err := h.registration(2)
	require.NoError(t, err)
	require.Empty(t, other.ContainerID)
}

func TestCollectorNeverAdoptsForeignContainer(t *testing.T) {
	reg := collectorRegistration{ContainerID: "ours"}
	v := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "ours", Name: "/" + collectorName, State: &container.State{}},
		Config:            &container.Config{Image: collectorImage, Labels: map[string]string{collectorLabel: "1"}},
	}
	require.True(t, ownsCollector(v, reg, 1))
	require.False(t, ownsCollector(v, reg, 2))
	require.False(t, ownsCollector(v, collectorRegistration{}, 1))
	v.ID = "other"
	require.False(t, ownsCollector(v, reg, 1))
	v.ID = "ours"
	v.Config.Image = "other"
	require.False(t, ownsCollector(v, reg, 1))
}
