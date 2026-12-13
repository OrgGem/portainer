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
