package stacks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	dc "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/images"
	"github.com/portainer/portainer/api/docker/runtimeoptions"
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
	call("POST", path+"&action=install&hostId=id&image=bad%20image", true, 400)
	call("POST", path+"&action=install&hostId=id&image=https://registry.local/vector:0.63.0", true, 400)
	call("POST", path+"&action=downgrade&hostId=id&image=registry.local/vector:0.63.0", true, 400)
	call("POST", path+"&action=stop&hostId=id&image=registry.local/vector:0.63.0", true, 400)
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

type fakeImageLister struct {
	items []image.Summary
	err   error
}

func (f fakeImageLister) ImageList(context.Context, image.ListOptions) ([]image.Summary, error) {
	return f.items, f.err
}

func TestListVectorImagesAndCustomOwnership(t *testing.T) {
	found := listVectorImages(t.Context(), fakeImageLister{items: []image.Summary{
		{RepoTags: []string{"alpine:latest", "nginx:1.27"}},
		{RepoTags: []string{"registry.local:5000/infra/vector:0.63.0-alpine", "timberio/vector:0.63.0-alpine"}},
		{RepoTags: []string{"<none>:<none>"}, RepoDigests: []string{"timberio/vector@sha256:de96ff111a4a060b655d75d0d2a3ced2e6d8c83399803b726e4800fc2a1dd343"}},
		{RepoTags: []string{"CUSTOM/My-Vector:dev", "registry.local:5000/infra/vector:0.63.0-alpine"}},
	}})
	require.Equal(t, []string{
		"CUSTOM/My-Vector:dev",
		"registry.local:5000/infra/vector:0.63.0-alpine",
		"timberio/vector:0.63.0-alpine",
		"timberio/vector@sha256:de96ff111a4a060b655d75d0d2a3ced2e6d8c83399803b726e4800fc2a1dd343",
	}, found)

	require.True(t, validCollectorImage("registry.local:5000/infra/vector:0.63.0-alpine"))
	require.True(t, validCollectorImage("my-custom-log-collector:latest"))
	require.False(t, validCollectorImage(""))
	require.False(t, validCollectorImage("-leading-dash"))
	require.False(t, validCollectorImage("bad image"))
	require.False(t, validCollectorImage("https://registry.local/vector:0.63.0"))

	// Exact-host registry matching must never send DockerHub credentials to private hosts
	// and must not match unrelated hostnames by substring.
	regs := []portainer.Registry{
		{ID: 1, Type: portainer.DockerHubRegistry, URL: "docker.io", Username: "hubuser", Authentication: true},
		{ID: 2, Type: portainer.CustomRegistry, URL: "https://reg.internal:5000/v2", Authentication: true},
		{ID: 3, Type: portainer.EcrRegistry, URL: "123456789012.dkr.ecr.ap-southeast-1.amazonaws.com", Authentication: true},
	}
	parsedPrivate, err := images.ParseImage(images.ParseImageOptions{Name: "other.internal/infra/vector:0.63.0"})
	require.NoError(t, err)
	require.Nil(t, images.MatchManagedRegistry(parsedPrivate, regs))

	parsedSubstring, err := images.ParseImage(images.ParseImageOptions{Name: "evil-reg.internal:5000/infra/vector:0.63.0"})
	require.NoError(t, err)
	require.Nil(t, images.MatchManagedRegistry(parsedSubstring, regs))

	parsedExact, err := images.ParseImage(images.ParseImageOptions{Name: "reg.internal:5000/infra/vector:0.63.0"})
	require.NoError(t, err)
	matched := images.MatchManagedRegistry(parsedExact, regs)
	require.NotNil(t, matched)
	require.Equal(t, portainer.RegistryID(2), matched.ID)

	parsedECR, err := images.ParseImage(images.ParseImageOptions{Name: "123456789012.dkr.ecr.ap-southeast-1.amazonaws.com/vector:0.63.0"})
	require.NoError(t, err)
	matched = images.MatchManagedRegistry(parsedECR, regs)
	require.NotNil(t, matched)
	require.Equal(t, portainer.RegistryID(3), matched.ID)

	parsedHub, err := images.ParseImage(images.ParseImageOptions{Name: "timberio/vector:0.63.0-alpine"})
	require.NoError(t, err)
	matched = images.MatchManagedRegistry(parsedHub, regs)
	require.NotNil(t, matched)
	require.Equal(t, portainer.RegistryID(1), matched.ID)

	customImg := "registry.local:5000/infra/my-agent:v1"
	reg := collectorRegistration{ContainerID: "ours", Volume: "owned", InstalledImage: customImg}
	v := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "ours", Name: "/" + collectorName, State: &container.State{}},
		Mounts:            []container.MountPoint{{Destination: "/config", Name: "owned-config"}, {Destination: "/var/lib/vector", Name: "owned-data", RW: true}, {Destination: "/exports", Name: "owned", RW: true}},
		Config:            &container.Config{Image: customImg, Labels: map[string]string{collectorLabel: "1"}},
	}
	require.True(t, ownsCollector(v, reg, 1))
	v.Config.Image = "other"
	require.False(t, ownsCollector(v, reg, 1))
}

// Mandatory Test #6 (Backend): Paused Vector collector with runtime drift keeps Paused state for recovery.
func TestCollectorPausedRuntimeDriftPreservesRecoveryStatus(t *testing.T) {
	h, db, _, ep := managedFixture(t)
	t.Setenv("PORTAINER_VECTOR_LOCAL_PILOT", "1")
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ep.URL = "unix://" + sock
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	h.DockerClientFactory = dc.NewClientFactory(nil, nil)

	reg := collectorRegistration{
		HostID:          "host-drift",
		ContainerID:     "vec-paused-1",
		InstalledImage:  collectorImage,
		Volume:          "owned-vol",
		Paused:          true,
		SyncState:       "Paused",
		AppliedRevision: 2,
		DesiredRevision: 2,
		Runtime: &runtimeoptions.Options{
			Env: []runtimeoptions.Variable{{Name: "ZONE", Value: "prod"}},
		},
	}
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &reg))

	l, err := net.Listen("unix", sock)
	require.NoError(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("API-Version", "1.45")
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/_ping"):
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(p, "/info"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID":     "host-drift",
				"OSType": "linux",
				"Swarm":  map[string]any{"LocalNodeState": "inactive"},
			})
		case strings.HasSuffix(p, "/images/json"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"RepoTags": []string{"timberio/vector:0.63.0-alpine"}},
			})
		case strings.HasSuffix(p, "/containers/"+collectorName+"/json"):
			// Stopped & owned, but has an unexpected DRIFT=1 env var violating empty Runtime options.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":    "vec-paused-1",
				"Name":  "/" + collectorName,
				"State": map[string]any{"Running": false, "Restarting": false, "Paused": false},
				"Config": map[string]any{
					"Image":  collectorImage,
					"Env":    []string{"DRIFT=1"},
					"Labels": map[string]string{collectorLabel: "1"},
				},
				"HostConfig": map[string]any{
					"NetworkMode": "bridge",
				},
				"Mounts": []map[string]any{
					{"Destination": "/config", "Name": "owned-vol-config", "RW": false},
					{"Destination": "/var/lib/vector", "Name": "owned-vol-data", "RW": true},
					{"Destination": "/exports", "Name": "owned-vol", "RW": true},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "not found"})
		}
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	status := h.manageCollectorWithImage(t.Context(), ep, "status", "", "", "", nil)
	require.True(t, status.Paused)
	require.False(t, status.Running)
	require.Equal(t, "Paused", status.SyncState, "paused collector with runtime drift must retain Paused SyncState for recovery")
	require.Contains(t, status.Problem, "Vector container settings changed")
	require.Contains(t, status.AvailableImages, "timberio/vector:0.63.0-alpine")

	// Start and upgrade must remain blocked until drift is resolved via configure or remove.
	started := h.manageCollectorWithImage(t.Context(), ep, "start", "host-drift", "", "", nil)
	require.Contains(t, started.Problem, "Vector container settings changed")
	upgraded := h.manageCollectorWithImage(t.Context(), ep, "upgrade", "host-drift", "vec-paused-1", "", nil)
	require.Contains(t, upgraded.Problem, "Vector container settings changed")
}

// L2: Chunked / HTTP2 POST with ContentLength == -1 and empty body must not be rejected with 400.
func TestCollectorChunkedEmptyPostBodyAccepted(t *testing.T) {
	h, db, _, ep := managedFixture(t)
	h.DockerClientFactory = nil
	ep.Type = portainer.AgentOnDockerEnvironment
	ep.URL = "tcp://host:9001"
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))

	// Empty chunked POST to stop must NOT return 400 "Invalid collector container settings".
	reqStop := operatorRequest(http.MethodPost, "/stacks/log-mappings/collector?environmentId=1&action=stop&hostId=host-1", "", true)
	reqStop.Body = io.NopCloser(bytes.NewReader(nil))
	reqStop.ContentLength = -1
	wStop := httptest.NewRecorder()
	h.ServeHTTP(wStop, reqStop)
	require.NotEqual(t, http.StatusBadRequest, wStop.Code, wStop.Body.String())

	// Empty chunked POST to install must NOT return 400.
	reqInstall := operatorRequest(http.MethodPost, "/stacks/log-mappings/collector?environmentId=1&action=install&hostId=host-1", "", true)
	reqInstall.Body = io.NopCloser(bytes.NewReader(nil))
	reqInstall.ContentLength = -1
	wInstall := httptest.NewRecorder()
	h.ServeHTTP(wInstall, reqInstall)
	require.NotEqual(t, http.StatusBadRequest, wInstall.Code, wInstall.Body.String())

	// Non-empty chunked POST to stop MUST still return 400.
	reqBad := operatorRequest(http.MethodPost, "/stacks/log-mappings/collector?environmentId=1&action=stop&hostId=host-1", "", true)
	reqBad.Body = io.NopCloser(bytes.NewReader([]byte(`{}`)))
	reqBad.ContentLength = -1
	wBad := httptest.NewRecorder()
	h.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)
}
