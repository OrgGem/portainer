package stacks

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestLogDraftsScopeAndVersion(t *testing.T) {
	h, _, _, _ := managedFixture(t)
	h.DockerClientFactory = nil
	call := func(method, path string, change logexport.Change, admin bool, status int) []byte {
		body, err := json.Marshal(change)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(method, "/stacks/log-mappings"+path, string(body), admin))
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.Bytes()
	}
	const detail = "?environmentId=1&detail=1"
	dest := logexport.Change{Action: "destination", Name: "archive", Kind: "Host"}
	call("PUT", detail, dest, false, 403)
	call("GET", detail, dest, false, 403)
	call("PUT", detail, dest, true, 200)
	call("PUT", detail, dest, true, 409)
	var env logDetails
	require.NoError(t, json.Unmarshal(call("GET", detail, dest, true, 200), &env))
	require.Len(t, env.Sources, 1)
	require.Equal(t, []string{"web"}, env.Sources[0].Services)
	change := logexport.Change{Version: 1, Action: "save", SourceID: env.Sources[0].ID, Definition: logexport.Definition{
		Service: "web", DestinationID: env.Config.Destinations[0].ID, Path: "app/access", Parser: "json", Stream: "both", TemplateID: "http", Format: logexport.Format{Codec: "CSV", Separator: ",", Fields: []logexport.Field{{Enabled: true, Name: "status", Source: "app.http.status", Type: "integer"}}}}}
	change.Definition.Filter = &logexport.Filter{Mode: "AND", Conditions: []logexport.Condition{{Source: "app.user", Operator: "regex", Value: "["}}}
	call("PUT", detail, change, true, 400)
	change.Definition.Filter.Conditions[0].Value = "^private-name$"
	call("PUT", detail, change, false, 403)
	call("PUT", detail, change, true, 200)
	require.NoError(t, json.Unmarshal(call("GET", detail, dest, true, 200), &env))
	require.Equal(t, change.Definition.Filter, env.Config.Rules[0].Definition.Filter)
	rows := call("GET", "", dest, true, 200)
	require.NotContains(t, string(rows), "private-name")
	require.Contains(t, string(rows), `"ConditionCount":1`)
	call("PUT", detail, change, true, 409)
	change.Version++
	call("PUT", detail, change, true, 400)
	require.NotContains(t, string(call("GET", "", change, false, 200)), "archive")
	for _, tc := range []struct {
		filter       string
		total, count int
	}{{"?q=APP&kind=Host&codec=CSV", 1, 1}, {"?offset=25", 1, 0}, {"?kind=S3", 0, 0}, {"?environmentId=2", 0, 0}} {
		var inv logInventory
		require.NoError(t, json.Unmarshal(call("GET", tc.filter, change, true, 200), &inv))
		require.Equal(t, tc.total, inv.Total)
		require.Len(t, inv.Items, tc.count)
	}
}

func TestReplicaOverridesAndLifecycle(t *testing.T) {
	stack := portainer.Stack{ID: 42, Name: "payment", Type: portainer.DockerComposeStack, EndpointID: 7, CreationDate: 10}
	items := []container.Summary{{ID: "first", Names: []string{"/api"}, Labels: map[string]string{"com.docker.compose.project": "payment", "com.docker.compose.service": "api"}}, {ID: "second", Names: []string{"/job"}, Labels: map[string]string{"com.docker.compose.project": "payment", "com.docker.compose.service": "job"}}, {ID: "solo", Names: []string{"/proxy"}}}
	env := logDetails{Sources: logSources(7, []portainer.Stack{stack}, items, false)}
	rule := func(src, dest, service string) logexport.Rule {
		return logexport.Rule{SourceID: src, Definition: logexport.Definition{Service: service, DestinationID: dest}}
	}
	env.Config.Rules = []logexport.Rule{rule("stack/42/10", "a", ""), rule("stack/42/10", "a", "api"), rule("stack/42/10", "b", ""), rule("container/solo", "b", "")}
	rows := env.rows()
	require.Len(t, rows[0].Containers, 1)
	require.Equal(t, "second", rows[0].Containers[0].ID)
	require.Equal(t, "first", rows[1].Containers[0].ID)
	require.Len(t, rows[2].Containers, 2)
	require.Equal(t, "solo", rows[3].Containers[0].ID)
	env.Config.Rules[0].EnabledBy = 2
	require.Len(t, env.rows()[0].Containers, 2, "a draft service rule cannot suppress an active stack rule")
	env.Config.Rules[1].EnabledBy = 2
	require.Len(t, env.rows()[0].Containers, 1)
	items[2].ID = "replacement"
	stack.CreationDate++
	env.Sources = logSources(7, []portainer.Stack{stack}, items, false)
	for _, row := range env.rows() {
		require.Equal(t, "Missing source", row.Status)
		require.Empty(t, row.Containers)
	}
}

func TestCollectorTrackedStop(t *testing.T) {
	h, db, _, ep := managedFixture(t)
	h.DockerClientFactory = nil
	reg := collectorRegistration{HostID: "private-host", ContainerID: "collector", HotReload: true, DesiredRevision: 5, AppliedRevision: 5, SyncState: "Synced", OperationID: "old-vector-attempt"}
	require.NoError(t, h.registerCollector(ep, reg))
	c := logexport.Config{Rules: []logexport.Rule{
		{ID: "gone", SourceID: "container/gone", EnabledBy: 2, Definition: logexport.Definition{DestinationID: "host"}},
		{ID: "second", SourceID: "container/second", EnabledBy: 2, Definition: logexport.Definition{DestinationID: "host"}},
	}, Destinations: []logexport.Destination{{ID: "host", Kind: "Host"}}}
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, []byte("1"), &c))
	call := func(method, path, body string, admin bool, code int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(method, "/stacks/log-mappings"+path, body, admin))
		require.Equal(t, code, w.Code, w.Body.String())
		return w
	}
	const update = "?environmentId=1&track=true"
	const stop = `{"Version":0,"Action":"stop","SourceID":"container/gone","ID":"gone"}`
	call("PUT", update, stop, false, 403)
	first := call("PUT", update, stop, true, 202)
	require.Equal(t, "4", first.Header().Get("Retry-After"))
	var saved logexport.ChangeResult
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &saved))
	require.Equal(t, 1, saved.Version)
	require.NotNil(t, saved.Operation)
	require.NotEmpty(t, saved.Operation.ID)
	require.NotEqual(t, reg.OperationID, saved.Operation.ID)
	require.EqualValues(t, 6, saved.Operation.Revision)
	require.NotContains(t, first.Body.String(), reg.HostID)
	call("PUT", update, stop, true, 409)
	path := "/collector?environmentId=1&requestId=" + saved.Operation.ID
	denied := call("GET", path, "", false, 403)
	require.NotContains(t, denied.Body.String(), reg.HostID)
	var st collectorStatus
	require.NoError(t, json.Unmarshal(call("GET", path, "", true, 200).Body.Bytes(), &st))
	require.True(t, st.Offline)
	require.True(t, st.PendingStop)
	require.Equal(t, []string{"gone", "second"}, st.BlockingRules)
	require.Equal(t, saved.Operation, st.Request)
	require.False(t, routingConfirmed(st, *saved.Operation, "stop"))
	var rt runtimeStatus
	require.NoError(t, json.Unmarshal(call("GET", "/runtime?environmentId=1&ruleId=gone", "", true, 200).Body.Bytes(), &rt))
	require.True(t, rt.PendingStop)
	require.Equal(t, "Offline", rt.SyncState)
	require.Equal(t, "Unknown", rt.Delivery)
	require.EqualValues(t, 5, rt.AppliedRevision)
	require.EqualValues(t, 6, rt.DesiredRevision)
	require.Equal(t, st.Request, rt.Request)
	call("PUT", update, `{"Version":1,"Action":"stop","SourceID":"container/second","ID":"second"}`, true, 202)
	call("GET", path, "", true, 409)
	call("PUT", update, `{"Version":2,"Action":"delete","SourceID":"container/gone","ID":"gone"}`, true, 409)
	current, err := h.registration(ep.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"gone", "second"}, current.StoppingRules)
	require.NotEqual(t, saved.Operation.ID, current.Request.ID)
	require.EqualValues(t, 7, current.Request.Revision)
	require.NotContains(t, call("GET", "?environmentId=1&detail=1", "", true, 200).Body.String(), current.Request.ID)
}
