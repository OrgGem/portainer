package endpoints

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/portainer/portainer/api/traffic"
	"github.com/stretchr/testify/require"
)

func setupTopology(t *testing.T) *Handler {
	t.Helper()
	_, db := datastore.MustNewTestStore(t, true, false)
	h := NewHandler(security.NewRequestBouncer(t.Context(), db, nil, nil))
	h.DataStore = db
	for _, ep := range []portainer.Endpoint{
		{ID: 1, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"},
		{ID: 2, Type: portainer.AgentOnDockerEnvironment, Status: portainer.EndpointStatusDown},
		{ID: 3, Type: portainer.EdgeAgentOnDockerEnvironment},
		{ID: 4, Type: portainer.DockerEnvironment, ContainerEngine: portainer.ContainerEnginePodman},
		{ID: 5, Type: portainer.DockerEnvironment, URL: "tcp://remote:2376"},
	} {
		require.NoError(t, db.Endpoint().Create(&ep))
	}
	return h
}

func topologyRequest(id, query string, tokenRole, currentRole portainer.UserRole, scope portainer.EndpointID) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/endpoints/"+id+"/topology"+query, nil)
	r = mux.SetURLVars(r, map[string]string{"id": id})
	token := &portainer.TokenData{ID: 42, Role: tokenRole}
	r = r.WithContext(security.StoreTokenData(r, token))
	r = r.WithContext(security.StoreScopedTokenData(r.Context(), &portainer.ScopedTokenData{TokenData: token, EndpointID: scope}))
	return r.WithContext(security.StoreRestrictedRequestContext(r, &security.RestrictedRequestContext{
		IsAdmin: security.IsAdminRole(tokenRole), UserID: token.ID, User: &portainer.User{ID: token.ID, Role: currentRole},
	}))
}

func getTopology(t *testing.T, h *Handler, id, query string) topologyResponse {
	t.Helper()
	w := httptest.NewRecorder()
	r := topologyRequest(id, query, portainer.AdministratorRole, portainer.AdministratorRole, portainer.UnscopedToken)
	require.Nil(t, h.endpointTopology(w, r))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.NotContains(t, w.Body.String(), "private")
	var view topologyResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &view))
	require.Positive(t, view.SampledAt)
	require.NotNil(t, view.Unavailable)
	return view
}

func TestTopologyAuthorizationAndLayerValidation(t *testing.T) {
	h := setupTopology(t)
	admin, standard := portainer.AdministratorRole, portainer.StandardUserRole
	r := topologyRequest("1", "", admin, admin, portainer.UnscopedToken)
	require.True(t, h.Match(r, &mux.RouteMatch{}))
	r.Method = http.MethodPost
	require.False(t, h.Match(r, &mux.RouteMatch{}))
	for _, tc := range []struct {
		name string
		r    *http.Request
		want int
	}{
		{"no identity", httptest.NewRequest(http.MethodGet, "/", nil), http.StatusForbidden},
		{"member", topologyRequest("1", "", standard, standard, 1), http.StatusForbidden},
		{"demoted admin", topologyRequest("1", "", admin, standard, 1), http.StatusForbidden},
		{"wrong environment", topologyRequest("1", "", admin, admin, 2), http.StatusForbidden},
		{"removed environment", topologyRequest("7", "", admin, admin, 7), http.StatusForbidden},
		{"invalid id", topologyRequest("0", "", admin, admin, 1), http.StatusBadRequest},
		{"edge", topologyRequest("3", "", admin, admin, 3), http.StatusBadRequest},
		{"podman", topologyRequest("4", "", admin, admin, 4), http.StatusBadRequest},
		{"bad layer", topologyRequest("1", "?layers=traffic,unknown", admin, admin, 1), http.StatusBadRequest},
		{"duplicate", topologyRequest("1", "?layers=logs,logs", admin, admin, 1), http.StatusBadRequest},
		{"duplicate parameter", topologyRequest("1", "?layers=stacks&layers=traffic", admin, admin, 1), http.StatusBadRequest},
		{"empty parameter", topologyRequest("1", "?layers=", admin, admin, 1), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			err := h.endpointTopology(w, tc.r)
			require.NotNil(t, err)
			require.Equal(t, tc.want, err.StatusCode)
			require.Empty(t, w.Body.String())
		})
	}
}

func TestTopologyAgentReadOnly(t *testing.T) {
	h := setupTopology(t)
	// No Docker client or ProxyManager. Even an offline Agent can display its
	// last configuration, with no reconciliation or claims of being live.
	for _, stack := range []portainer.Stack{
		{ID: 11, EndpointID: 2, Type: portainer.DockerComposeStack, Name: "cart", CreationDate: 45, Status: portainer.StackStatusActive, Env: []portainer.Pair{{Name: "private"}}},
		{ID: 12, EndpointID: 1, Type: portainer.DockerComposeStack, Name: "private-other"},
		{ID: 13, EndpointID: 2, Type: portainer.DockerSwarmStack, Name: "private-swarm"},
	} {
		require.NoError(t, h.DataStore.Stack().Create(&stack))
	}
	state := traffic.State{
		Status: "Applying", Pair: traffic.Pair{Token: "private-token"},
		Applied: traffic.Revision{Number: 2}, Pending: &traffic.Revision{Number: 3},
		Retiring: &traffic.Pair{Token: "private-retiring"},
	}
	db := h.DataStore.Connection()
	require.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(2), &state))
	dest := logexport.Destination{ID: uuid.NewString(), Name: "private-host", Kind: "Host"}
	reg := logexport.CollectorRegistration{ContainerID: strings.Repeat("a", 64), DesiredRevision: 8, AppliedRevision: 7, SyncState: "Pending", LastError: "private-error"}
	rule := logexport.Rule{ID: uuid.NewString(), SourceID: "stack/11/45", SourceName: "private-source", EnabledBy: 1, Definition: logexport.Definition{DestinationID: dest.ID, Service: "api", Path: "private-path"}}
	replica := strings.Repeat("e", 64)
	reg.HotReload = true
	rule.EnabledAt = 42
	reg.ActiveRoutes = []string{rule.ID + "/42/" + replica, rule.ID + "/41/" + strings.Repeat("c", 64), rule.ID + "/42/private-value", uuid.NewString() + "/42/" + replica}
	cfg := logexport.Config{Rules: []logexport.Rule{rule}, Destinations: []logexport.Destination{dest}}
	require.NoError(t, db.UpdateObject(logexport.Bucket, portainer.LogCollectorKey(2), &reg))
	require.NoError(t, db.UpdateObject(logexport.Bucket, []byte("2"), &cfg))

	view := getTopology(t, h, "2", "")
	require.Equal(t, portainer.EndpointID(2), view.EndpointID)
	require.Empty(t, view.Unavailable)
	require.Equal(t, &[]topologyStack{{ID: 11, Name: "cart", CreationDate: 45, Status: portainer.StackStatusActive}}, view.Stacks)
	require.NotNil(t, view.Traffic)
	require.Equal(t, 2, view.Traffic.Revision)
	require.NotNil(t, view.Logs)
	require.True(t, view.Logs.Managed)
	require.Equal(t, reg.ContainerID, view.Logs.ContainerID)
	require.Equal(t, "Pending", view.Logs.SyncState)
	require.Equal(t, reg.AppliedRevision, view.Logs.AppliedRevision)
	require.Equal(t, reg.DesiredRevision, view.Logs.DesiredRevision)
	require.Equal(t, []logexport.TopologyRule{{ID: rule.ID, SourceID: rule.SourceID, Service: "api", Kind: "Host", DestinationID: dest.ID, Enabled: true, Status: "Enabled", AppliedContainers: []string{replica}}}, view.Logs.Rules)
	var after traffic.State
	require.NoError(t, db.GetObject(portainer.TrafficBucket, portainer.TrafficKey(2), &after))
	require.Equal(t, state, after)
	var afterReg logexport.CollectorRegistration
	require.NoError(t, db.GetObject(logexport.Bucket, portainer.LogCollectorKey(2), &afterReg))
	require.Equal(t, reg, afterReg)

	cfg.Rules = nil
	require.NoError(t, db.UpdateObject(logexport.Bucket, []byte("2"), &cfg))
	view = getTopology(t, h, "2", "?layers=logs")
	require.Nil(t, view.Stacks)
	require.Nil(t, view.Traffic)
	require.Equal(t, []logexport.TopologyRule{}, view.Logs.Rules)
}

func TestTopologyUnavailableLayers(t *testing.T) {
	h := setupTopology(t)
	view := getTopology(t, h, "1", "")
	require.Equal(t, &[]topologyStack{}, view.Stacks)
	require.False(t, view.Traffic.Installed)
	require.False(t, view.Logs.Managed)
	require.Empty(t, view.Unavailable)
	view = getTopology(t, h, "5", "")
	require.Equal(t, []string{"traffic", "logs"}, view.Unavailable)
	require.NotNil(t, view.Stacks)
	require.Nil(t, view.Traffic)
	require.Nil(t, view.Logs)

	malformed := []string{"private-error"}
	require.NoError(t, h.DataStore.Connection().UpdateObject(logexport.Bucket, []byte("1"), &malformed))
	view = getTopology(t, h, "1", "?layers=traffic,logs")
	require.Equal(t, []string{"logs"}, view.Unavailable)
	require.Nil(t, view.Logs)
	require.Nil(t, view.Stacks)
	require.NotNil(t, view.Traffic)
	view = getTopology(t, h, "1", "?layers=stacks")
	require.Empty(t, view.Unavailable)
}

func TestTopologyVectorBindingsAndOverrides(t *testing.T) {
	h := setupTopology(t)
	s3 := logexport.S3Target{EnvironmentID: 2, Bucket: "private-bucket", Prefix: "private-prefix"}
	loki := logexport.LokiTarget{EnvironmentID: 2, Endpoint: "https://private.example", Tenant: "private-tenant"}
	elastic := logexport.ElasticTarget{EnvironmentID: 2, Endpoint: "https://private.example", IndexPrefix: "private-index"}
	h.LogTargets = logexport.TopologyTargets{
		S3:            []logexport.S3Target{s3},
		Loki:          map[portainer.EndpointID]logexport.LokiTarget{2: loki},
		Elasticsearch: map[portainer.EndpointID]logexport.ElasticTarget{2: elastic},
	}
	hostID, s3ID, lokiID, elasticID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	rule := func(dest, svc string, actor portainer.UserID) logexport.Rule {
		return logexport.Rule{
			ID: uuid.NewString(), EnabledBy: actor, SourceID: "stack/8/123",
			Definition: logexport.Definition{DestinationID: dest, Service: svc, Path: "private-path"},
		}
	}
	cfg := logexport.Config{
		S3Bindings:     map[string]string{s3ID: s3.Fingerprint()},
		SearchBindings: map[string]string{lokiID: loki.Fingerprint(), elasticID: elastic.Fingerprint()},
		Destinations: []logexport.Destination{
			{ID: hostID, Kind: "Host"}, {ID: s3ID, Kind: "S3"}, {ID: lokiID, Kind: "Loki"}, {ID: elasticID, Kind: "Elasticsearch"},
		},
		Rules: []logexport.Rule{
			rule(hostID, "", 1), rule(hostID, "api", 0), rule(hostID, "worker", 0),
			rule(s3ID, "", 1), rule(lokiID, "api", 0), rule(elasticID, "", 1),
			rule(uuid.NewString(), "deleted", 1), rule(hostID, "/private", 0),
		},
	}
	cfg.Rules[5].SourceID = "container/" + strings.Repeat("f", 64)
	reg := logexport.CollectorRegistration{
		SyncState: "private-message", ContainerID: "private-id", StoppingRules: []string{cfg.Rules[2].ID},
	}
	db := h.DataStore.Connection()
	require.NoError(t, db.UpdateObject(logexport.Bucket, portainer.LogCollectorKey(2), &reg))
	require.NoError(t, db.UpdateObject(logexport.Bucket, []byte("2"), &cfg))
	view := getTopology(t, h, "2", "?layers=logs")
	require.Equal(t, "Unverified", view.Logs.SyncState)
	require.Empty(t, view.Logs.ContainerID)
	require.Len(t, view.Logs.Rules, 6)
	for i, status := range []string{"Enabled", "Draft", "Pending stop", "Enabled", "Stopped", "Enabled"} {
		require.Equal(t, status, view.Logs.Rules[i].Status)
		require.Equal(t, cfg.Rules[i].Definition.Service, view.Logs.Rules[i].Service)
		require.Equal(t, cfg.Rules[i].SourceID, view.Logs.Rules[i].SourceID)
	}
	// Replacing the catalog must not implicitly approve a new target.
	h.LogTargets.S3[0].Prefix = "private-other"
	h.LogTargets.Loki[2] = logexport.LokiTarget{EnvironmentID: 2, Endpoint: "https://other.example"}
	delete(h.LogTargets.Elasticsearch, 2)
	view = getTopology(t, h, "2", "?layers=logs")
	for _, row := range view.Logs.Rules[3:] {
		require.Equal(t, "Unlinked", row.Status)
	}
	require.Empty(t, getTopology(t, h, "1", "?layers=logs").Logs.Rules)
}

func TestTopologyHistoryRequiresExplicitLayer(t *testing.T) {
	h := setupTopology(t)
	db := h.DataStore.Connection()
	key := portainer.TrafficKey(2)
	state := traffic.State{Pair: traffic.Pair{Token: "private-token"}, Applied: traffic.Revision{Number: 3}, History: []traffic.Revision{{Number: 3}, {Number: 2, Marker: "private-marker"}}}
	require.NoError(t, db.UpdateObject(portainer.TrafficBucket, key, &state))
	require.Nil(t, getTopology(t, h, "2", "").History)
	only := getTopology(t, h, "2", "?layers=history")
	require.Empty(t, only.Unavailable)
	require.Nil(t, only.Traffic)
	require.Nil(t, only.Stacks)
	require.Nil(t, only.Logs)
	require.NotNil(t, only.History)
	require.Len(t, *only.History, 2)
	require.Equal(t, 2, (*only.History)[1].Revision)
	both := getTopology(t, h, "2", "?layers=traffic,history")
	require.Equal(t, *both.Traffic, (*both.History)[0])
	require.Equal(t, &[]traffic.Topology{}, getTopology(t, h, "1", "?layers=history").History)
	require.Equal(t, []string{"history"}, getTopology(t, h, "5", "?layers=history").Unavailable)
	state.History[1].Routes = []traffic.Route{{Host: "private:secret@host.test"}}
	require.NoError(t, db.UpdateObject(portainer.TrafficBucket, key, &state))
	both = getTopology(t, h, "2", "?layers=traffic,history")
	require.Equal(t, []string{"history"}, both.Unavailable)
	require.Nil(t, both.History)
	require.Equal(t, 3, both.Traffic.Revision)
}
