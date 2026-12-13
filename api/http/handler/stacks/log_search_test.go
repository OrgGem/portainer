package stacks

import (
	"net/http/httptest"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func TestFeedKeepsDestinationsIndependent(t *testing.T) {
	rt := &logRuntime{status: map[string]runtimeStatus{}}
	feed := &logFeed{ctx: t.Context(), routes: map[string]*logRoute{}}
	targets := map[string]exportTarget{}
	for _, name := range []string{"Host", "S3", "Loki"} {
		target := exportTarget{endpoint: &portainer.Endpoint{ID: 7}, replica: logReplica{ID: "replica"}, rule: logexport.Rule{SourceID: "stack/9/11", ID: name, EnabledAt: 2, Definition: logexport.Definition{Stream: "both"}}}
		targets[name] = target
		feed.routes[name] = &logRoute{target: target, queue: make(chan logexport.Event, 1)}
	}
	require.Len(t, groupFeeds(targets), 1)
	feed.routes["Loki"].queue <- logexport.Event{}
	require.NoError(t, feed.distribute(rt, logexport.Event{Time: time.Unix(0, 1), Stream: "stdout"}))
	require.Empty(t, feed.routes["S3"].queue)
	event := logexport.Event{Time: time.Unix(1, 0), Stream: "stderr", Message: "test"}
	require.NoError(t, feed.distribute(rt, event))
	require.Equal(t, event, <-feed.routes["Host"].queue)
	require.Equal(t, event, <-feed.routes["S3"].queue)
	require.EqualValues(t, 1, rt.status["Loki"].Live.Dropped)
	require.Zero(t, rt.status["S3"].Live.Dropped)
	feed.routes["Host"].target.rule.Definition.Stream = "stdout"
	require.NoError(t, feed.distribute(rt, event))
	require.Empty(t, feed.routes["Host"].queue)
	require.Len(t, feed.routes["S3"].queue, 1)
}

func TestLocalSearchApprovalAndRevocation(t *testing.T) {
	h, store, stack, ep := managedFixture(t)
	h.DockerClientFactory = nil
	target := logexport.LokiTarget{EnvironmentID: ep.ID, Name: "Review", Endpoint: "https://loki.example", Tenant: "private-tenant", TokenFile: "/private/secret", GrafanaURL: "https://grafana.example", DashboardUID: "logs", DatasourceUID: "loki"}
	rt := &logRuntime{ctx: t.Context(), binary: "/invalid/vector", search: map[portainer.EndpointID]logexport.LokiTarget{ep.ID: target}, status: map[string]runtimeStatus{}}
	h.exports = rt
	call := func(admin bool, method, path string, change logexport.Change, status int) []byte {
		req, err := json.Marshal(change)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(method, "/stacks/log-mappings"+path, string(req), admin))
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.Bytes()
	}
	data := call(true, "GET", "?environmentId=1&detail=1", logexport.Change{}, 200)
	require.Contains(t, string(data), "https://grafana.example/d/logs")
	for _, secret := range []string{target.Tenant, target.TokenFile, target.Endpoint} {
		require.NotContains(t, string(data), secret)
	}
	admin := &portainer.User{Username: "operator", Role: portainer.AdministratorRole}
	require.NoError(t, store.User().Create(admin))
	src := logSources(ep.ID, []portainer.Stack{*stack}, nil, false)[0]
	change := logexport.Change{SourceID: src.ID, Action: "start-search", Binding: target.Fingerprint()}
	call(false, "PUT", "?environmentId=1", change, 403)
	call(true, "PUT", "?environmentId=1", change, 409) // offline
	change.Actor = admin.ID
	change.ApprovedBinding = change.Binding
	change.Name = target.Name
	c, err := logexport.Update(store, ep.ID, change, src.Name, nil, true)
	require.NoError(t, err)
	rule := c.Rules[0]
	worker := archiveWorker{search: true, actor: admin.ID, environment: ep.ID, activation: rule.EnabledAt}
	require.True(t, h.canFlushArchive(rt, worker, rule.ID))
	path := "/runtime?environmentId=1&ruleId=" + rule.ID
	call(true, "POST", path, logexport.Change{}, 400)
	admin.Role = portainer.StandardUserRole
	require.NoError(t, store.User().Update(admin.ID, admin))
	require.False(t, h.canFlushArchive(rt, worker, rule.ID))
	status := call(true, "GET", path, logexport.Change{}, 200)
	require.Contains(t, string(status), `"Suspended":true`)
}
