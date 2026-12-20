package endpoints

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/crypto"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/traffic"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTopologyObservedAccess(t *testing.T) {
	h := setupTopology(t)
	admin, member := portainer.AdministratorRole, portainer.StandardUserRole
	r := topologyRequest("1", "/observed", admin, admin, portainer.UnscopedToken)
	require.True(t, h.Match(r, &mux.RouteMatch{}))
	r.Method = http.MethodPost
	require.False(t, h.Match(r, &mux.RouteMatch{}))
	for _, tc := range []struct {
		name string
		r    *http.Request
		want int
	}{
		{"missing", httptest.NewRequest(http.MethodGet, "/", nil), 403},
		{"nonadmin", topologyRequest("1", "", member, member, 1), 403},
		{"demoted", topologyRequest("1", "", admin, member, 1), 403},
		{"wrong environment", topologyRequest("1", "", admin, admin, 2), 403},
		{"missing environment", topologyRequest("8", "", admin, admin, 8), 403},
		{"edge", topologyRequest("3", "", admin, admin, 3), 400},
		{"podman", topologyRequest("4", "", admin, admin, 4), 400},
		{"remote", topologyRequest("5", "", admin, admin, 5), 400},
		{"window", topologyRequest("1", "?window=75", admin, admin, 1), 400},
		{"empty", topologyRequest("1", "?window=", admin, admin, 1), 400},
		{"duplicate", topologyRequest("1", "?window=60&window=60", admin, admin, 1), 400},
		{"unsupported", topologyRequest("1", "?container=foo", admin, admin, 1), 400},
		{"additional", topologyRequest("1", "?window=300&tail=100000", admin, admin, 1), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			err := h.endpointTopologyObserved(w, tc.r)
			require.NotNil(t, err)
			require.Equal(t, tc.want, err.StatusCode)
			require.Empty(t, w.Body.String())
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		})
	}
	for _, window := range []int{0, 60, 300, 900, 3600} {
		w := httptest.NewRecorder()
		path := "/observed"
		expected := window
		if window == 0 {
			expected = 300
		} else {
			path += "?window=" + strconv.Itoa(window)
		}
		require.Nil(t, h.endpointTopologyObserved(w, topologyRequest("1", path, admin, admin, 1)))
		var out traffic.Observed
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Equal(t, "not_installed", out.Status)
		require.NotNil(t, out.Routes)
		require.Equal(t, expected, out.Window)
		require.Equal(t, int64(expected), out.SampledAt-out.From)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
}

// Exercise the same SDK paths used with a Portainer Agent. Serving ordinary
// Docker API responses is sufficient. No custom telemetry endpoint is needed.
func TestTopologyObservedAgent(t *testing.T) {
	fips.InitFIPS(false)
	h := setupTopology(t)
	id := strings.Repeat("a", 64)
	now := time.Now().Unix()
	state := traffic.State{
		HostID: "private-host", Status: "Synced", Generation: 2,
		Pair: traffic.Pair{Token: "private-token", Proxy: id, ProxyID: "private-image"},
		Applied: traffic.Revision{Marker: "private-marker", Number: 5, Created: now - 3600, Routes: []traffic.Route{
			{Host: "private.test", Path: "/", Source: "10/100/web", AccessLog: true},
		}},
		Audit: []traffic.AuditEvent{{At: now - 3599, Action: "confirm", Result: "Synced", Revision: 5, Operation: "private-marker"}},
	}
	var logCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotEmpty(t, r.Header.Get(portainer.PortainerAgentSignatureHeader))
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.45")
			return
		}
		assert.Equal(t, http.MethodGet, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.45/info":
			_, _ = w.Write([]byte(`{"ID":"private-host","OSType":"linux","Swarm":{"LocalNodeState":"inactive"}}`))
		case "/v1.45/containers/" + id + "/json":
			_, _ = w.Write([]byte(`{"Id":"` + id + `","Image":"private-image","Config":{"Labels":{"io.portainer.traffic.owner":"private-token"}},"State":{"Running":true,"StartedAt":"2020-01-01T00:00:00Z"}}`))
		case "/v1.45/containers/" + id + "/logs":
			w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
			logCalls.Add(1)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ep, err := h.DataStore.Endpoint().Endpoint(2)
	require.NoError(t, err)
	ep.URL = "tcp://" + server.Listener.Addr().String()
	ep.Status = portainer.EndpointStatusUp
	require.NoError(t, h.DataStore.Endpoint().UpdateEndpoint(ep.ID, ep))
	signer := crypto.NewECDSAService("")
	_, _, err = signer.GenerateKeyPair()
	require.NoError(t, err)
	h.DockerClientFactory = dockerclient.NewClientFactory(signer, nil)
	db := h.DataStore.Connection()
	require.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(2), &state))
	admin := portainer.AdministratorRole
	w := httptest.NewRecorder()
	require.Nil(t, h.endpointTopologyObserved(w, topologyRequest("2", "/observed?window=60", admin, admin, 2)))
	require.NotContains(t, w.Body.String(), "private")
	var out traffic.Observed
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Equal(t, "ok", out.Status)
	require.Equal(t, id, out.ContainerID)
	require.Equal(t, int32(1), logCalls.Load())
	require.Equal(t, ep.ID, out.EndpointID)
	require.Equal(t, 5, out.Revision)
	require.Len(t, out.Routes, 1)
	require.True(t, out.Routes[0].Enabled)
	require.Zero(t, out.Routes[0].Count)
	// Reauthorization happens even immediately after a successful observation.
	errRead := h.endpointTopologyObserved(httptest.NewRecorder(), topologyRequest("2", "/observed?window=60", admin, admin, 1))
	require.NotNil(t, errRead)
	require.Equal(t, 403, errRead.StatusCode)
	require.Equal(t, int32(1), logCalls.Load())
}

func TestTopologyObservedSingleflightCallerCancelDoesNotPoisonPeer(t *testing.T) {
	fips.InitFIPS(false)
	h := setupTopology(t)
	id := strings.Repeat("b", 64)
	now := time.Now().Unix()
	state := traffic.State{
		HostID: "host-sf", Status: "Synced", Generation: 2,
		Pair: traffic.Pair{Token: "token-sf", Proxy: id, ProxyID: "image-sf"},
		Applied: traffic.Revision{Marker: "marker-sf", Number: 3, Created: now - 3600, ConfirmedAt: now - 3599, Routes: []traffic.Route{
			{Host: "app.test", Path: "/", Source: "10/100/web", AccessLog: true},
		}},
	}
	var logCalls atomic.Int32
	inLogs := make(chan struct{})
	releaseLogs := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("API-Version", "1.45")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.45/info":
			_, _ = w.Write([]byte(`{"ID":"host-sf","OSType":"linux","Swarm":{"LocalNodeState":"inactive"}}`))
		case "/v1.45/containers/" + id + "/json":
			_, _ = w.Write([]byte(`{"Id":"` + id + `","Image":"image-sf","Config":{"Labels":{"io.portainer.traffic.owner":"token-sf"}},"State":{"Running":true,"StartedAt":"2020-01-01T00:00:00Z"}}`))
		case "/v1.45/containers/" + id + "/logs":
			w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
			if logCalls.Add(1) == 1 {
				close(inLogs)
				<-releaseLogs
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ep, err := h.DataStore.Endpoint().Endpoint(2)
	require.NoError(t, err)
	ep.URL = "tcp://" + server.Listener.Addr().String()
	ep.Status = portainer.EndpointStatusUp
	require.NoError(t, h.DataStore.Endpoint().UpdateEndpoint(ep.ID, ep))
	signer := crypto.NewECDSAService("")
	_, _, err = signer.GenerateKeyPair()
	require.NoError(t, err)
	h.DockerClientFactory = dockerclient.NewClientFactory(signer, nil)
	require.NoError(t, h.DataStore.Connection().UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(2), &state))

	admin := portainer.AdministratorRole
	baseReqA := topologyRequest("2", "/observed?window=60", admin, admin, 2)
	ctxA, cancelA := context.WithCancel(baseReqA.Context())
	defer cancelA()
	reqA := baseReqA.WithContext(ctxA)
	reqB := topologyRequest("2", "/observed?window=60", admin, admin, 2)

	var wg sync.WaitGroup
	var outA, outB traffic.Observed
	doneA := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer close(doneA)
		w := httptest.NewRecorder()
		assert.Nil(t, h.endpointTopologyObserved(w, reqA))
		assert.NoError(t, json.Unmarshal(w.Body.Bytes(), &outA))
	}()

	select {
	case <-inLogs:
	case <-time.After(3 * time.Second):
		close(releaseLogs)
		t.Fatal("timed out waiting for Caller A to reach Docker logs")
	}

	go func() {
		defer wg.Done()
		w := httptest.NewRecorder()
		assert.Nil(t, h.endpointTopologyObserved(w, reqB))
		assert.NoError(t, json.Unmarshal(w.Body.Bytes(), &outB))
	}()

	// Give Caller B a brief moment to join the in-flight singleflight call,
	// then cancel Caller A before releasing the upstream Docker log read.
	time.Sleep(50 * time.Millisecond)
	cancelA()
	<-doneA
	close(releaseLogs)
	wg.Wait()

	require.Equal(t, "unavailable", outA.Status)
	require.Equal(t, "ok", outB.Status)
	require.Equal(t, int32(1), logCalls.Load())
}
