package stacks

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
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
	reg := collectorRegistration{ContainerID: "ours", Volume: "owned"}
	v := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "ours", Name: "/" + collectorName, State: &container.State{}},
		Mounts:            []container.MountPoint{{Destination: "/config", Name: "owned-config"}, {Destination: "/var/lib/vector", Name: "owned-data", RW: true}, {Destination: "/exports", Name: "owned", RW: true}},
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
	v.Config.Image = collectorImage
	reg.Storage = &logexport.CollectorStorage{HostWorker: true}
	require.False(t, ownsCollector(v, reg, 1))
	v.Config.Labels[workerLabel] = "1"
	require.False(t, ownsCollector(v, reg, 1))
	v.Mounts[2].RW = false
	require.True(t, ownsCollector(v, reg, 1))
	v.Config.Labels[workerLabel] = "2"
	require.False(t, ownsCollector(v, reg, 1))
}

func TestCollectorConcurrentHostClaim(t *testing.T) {
	h, db, _, local := managedFixture(t)
	remote := &portainer.Endpoint{ID: 2, Type: portainer.AgentOnDockerEnvironment, URL: "tcp://host:9001"}
	require.NoError(t, db.Endpoint().Create(remote))
	start := make(chan struct{})
	results := make(chan error, 2)
	reg := collectorRegistration{HostID: "same-host", ContainerID: "collector", Volume: "volume"}
	for _, ep := range []*portainer.Endpoint{local, remote} {
		go func() { <-start; results <- h.registerCollector(ep, reg) }()
	}
	close(start)
	a, b := <-results, <-results
	if b == nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.ErrorIs(t, b, errCollectorOwner)
	var owner portainer.EndpointID
	require.NoError(t, db.Connection().GetObject(logexport.Bucket, hostKey(reg.HostID), &owner))
	restarted := &Handler{DataStore: db}
	found, err := restarted.registration(owner)
	require.NoError(t, err)
	require.Equal(t, reg, found)
	require.ErrorIs(t, db.Endpoint().DeleteEndpoint(owner), dataservices.ErrCollectorRegistered)
	changed, err := db.Endpoint().Endpoint(owner)
	require.NoError(t, err)
	changed.URL = "unix:///other.sock"
	require.ErrorIs(t, db.Endpoint().UpdateEndpoint(owner, changed), dataservices.ErrCollectorRegistered)
	require.NoError(t, h.unregisterCollector(owner, reg))
	require.NoError(t, db.Endpoint().UpdateEndpoint(owner, changed))
	require.Error(t, h.registerCollector([]*portainer.Endpoint{local, remote}[owner-1], reg))
}
func TestCollectorLegacyOwnership(t *testing.T) {
	h, db, _, local := managedFixture(t)
	agent := &portainer.Endpoint{ID: 2, Type: portainer.AgentOnDockerEnvironment, URL: "tcp://host:9001"}
	require.NoError(t, db.Endpoint().Create(agent))
	reg := collectorRegistration{ContainerID: "old", HostID: "daemon", Volume: "old-volume"}
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, collectorKey(agent.ID), reg))
	require.ErrorIs(t, h.registerCollector(local, reg), errCollectorOwner)
	require.NoError(t, h.registerCollector(agent, reg))
	reg.HostID = "second"
	require.NoError(t, h.registerCollector(local, reg))
}

func TestCollectorOfflineIntent(t *testing.T) {
	h, db, _, ep := managedFixture(t)
	h.DockerClientFactory = nil
	t.Setenv("PORTAINER_VECTOR_HOT_RELOAD", " 8, 1 ")
	require.True(t, pilotCollector(ep.ID))
	require.False(t, pilotCollector(2))
	reg := collectorRegistration{HostID: "host", ContainerID: "collector", HotReload: true, SyncState: "Synced", AppliedRevision: 1, DesiredRevision: 1}
	require.NoError(t, h.registerCollector(ep, reg))
	c := logexport.Config{Rules: []logexport.Rule{{ID: "rule", SourceID: "container/gone", EnabledBy: 2}}}
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, []byte("1"), &c))
	call := func(body string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest("PUT", "/stacks/log-mappings?environmentId=1", body, true))
		require.Equal(t, code, w.Code, w.Body.String())
	}
	call(`{"Action":"stop","SourceID":"container/gone","ID":"rule","Version":0}`, 409)
	st := h.manageCollector(t.Context(), ep, "status", "")
	require.True(t, st.PendingStop)
	require.EqualValues(t, 2, st.DesiredRevision)
	require.EqualValues(t, 1, st.AppliedRevision)
	require.Equal(t, []string{"rule"}, st.StoppingRules)
	cfg, err := logexport.Read(db, ep.ID)
	require.NoError(t, err)
	require.Zero(t, cfg.Rules[0].EnabledBy)
	rows := logDetails{Config: cfg, Offline: true, pendingStops: st.StoppingRules}
	require.Equal(t, "Pending stop", rows.rows()[0].Status)
	call(`{"Action":"delete","SourceID":"container/gone","ID":"rule","Version":1}`, 409)
	require.NotEmpty(t, h.manageCollector(t.Context(), ep, "stop", "wrong-host").Problem)
	require.False(t, h.manageCollector(t.Context(), ep, "status", "").Paused)
	require.NotEmpty(t, h.manageCollector(t.Context(), ep, "stop", "host").Problem)
	paused, err := h.registration(ep.ID)
	require.NoError(t, err)
	require.True(t, paused.Paused)
	require.Equal(t, "Pausing", paused.SyncState)
}

type replicaInspector struct {
	errors []error
}

func (i *replicaInspector) ContainerInspect(context.Context, string) (container.InspectResponse, error) {
	err := i.errors[0]
	i.errors = i.errors[1:]
	return container.InspectResponse{}, err
}
func TestCollectorInspectReplica(t *testing.T) {
	unavailable := errors.New("Docker unavailable")
	for _, tc := range []struct {
		responses []error
		want      error
	}{
		{[]error{errdefs.ErrNotFound, nil}, nil},
		{[]error{errdefs.ErrNotFound, errdefs.ErrNotFound}, errdefs.ErrNotFound},
		{[]error{errdefs.ErrNotFound, unavailable}, unavailable},
		{[]error{unavailable}, unavailable},
	} {
		inspector := &replicaInspector{errors: tc.responses}
		_, err := inspectSource(t.Context(), inspector, "container")
		require.ErrorIs(t, err, tc.want)
		require.Empty(t, inspector.errors)
	}
}

func TestEdgeCollectorScope(t *testing.T) {
	h, db, _, ep := managedFixture(t)
	ep.Type = portainer.EdgeAgentOnDockerEnvironment
	ep.EdgeID = "edge"
	t.Setenv("PORTAINER_VECTOR_EDGE", "2")
	require.False(t, h.logEnvironmentAvailable(ep))
	t.Setenv("PORTAINER_VECTOR_EDGE", "1")
	t.Setenv("PORTAINER_VECTOR_HOT_RELOAD", "")
	require.False(t, h.logEnvironmentAvailable(ep))
	t.Setenv("PORTAINER_VECTOR_HOT_RELOAD", "1")
	require.True(t, h.logEnvironmentAvailable(ep))
	ep.Edge.AsyncMode = true
	require.False(t, h.logEnvironmentAvailable(ep))
	ep.Edge.AsyncMode = false
	ep.EdgeID = ""
	require.False(t, h.logEnvironmentAvailable(ep))
	ep.EdgeID = "edge"
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &collectorRegistration{ContainerID: "collector"}))
	t.Setenv("PORTAINER_VECTOR_EDGE", "")
	require.True(t, h.logEnvironmentAvailable(ep))
}
