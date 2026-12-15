package stacks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

type redeployProbe struct {
	stubStackDeployer
	apply func(portainer.EndpointID, bool, bool, bool)
}

func (p *redeployProbe) DeployComposeStack(_ context.Context, _ *portainer.Stack, ep *portainer.Endpoint, _ []portainer.Registry, prune, pull, recreate bool) error {
	p.apply(ep.ID, prune, pull, recreate)
	return nil
}

func TestAgentFileDeployment(t *testing.T) {
	h, store, s, ep := managedFixture(t)
	daemon, agent := mockDeploymentAgent(t, h, ep)
	require.NoError(t, store.User().Create(&portainer.User{Username: "first", Role: portainer.StandardUserRole}))
	require.NoError(t, store.User().Create(&portainer.User{ID: 2, Username: "operator", Role: portainer.AdministratorRole}))
	var err error
	h.FileService, err = filesystem.NewService(t.TempDir(), "")
	require.NoError(t, err)
	request := func(method, path, body string, admin bool) *httptest.ResponseRecorder {
		r := operatorRequest(method, "/stacks/1/"+path, body, admin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	page := func(admin bool) fileDeploymentPage {
		w := request("GET", "deployments", "", admin)
		require.Equal(t, 200, w.Code, w.Body.String())
		var p fileDeploymentPage
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &p))
		return p
	}
	post := func(version string, admin bool) int {
		return request("POST", "redeploy", fmt.Sprintf(`{"Version":%q}`, version), admin).Code
	}
	require.False(t, page(false).CanRedeploy)
	first := page(true)
	require.True(t, first.Agent)
	require.True(t, first.CanRedeploy)
	require.Equal(t, 403, post(first.Version, false))
	require.Equal(t, 400, request("POST", "redeploy", `{"Version":"v","Env":[]}`, true).Code)
	require.Equal(t, 409, post("different", true))
	target := *ep
	target.URL = "tcp://replacement:9001"
	require.NoError(t, store.Endpoint().UpdateEndpoint(ep.ID, &target))
	require.Equal(t, 409, post(first.Version, true))
	require.NoError(t, store.Endpoint().UpdateEndpoint(ep.ID, ep))
	require.Equal(t, 400, request("POST", "redeploy?endpointId=2", fmt.Sprintf(`{"Version":%q}`, first.Version), true).Code)
	require.Equal(t, 409, request("GET", "git/deployments", "", true).Code)
	type call struct {
		endpoint              portainer.EndpointID
		prune, pull, recreate bool
	}
	calls := make(chan call, 2)
	h.StackDeployer = &redeployProbe{apply: func(id portainer.EndpointID, prune, pull, recreate bool) {
		calls <- call{id, prune, pull, recreate}
	}}
	wait := func(status string) fileDeploymentPage {
		require.Eventually(t, func() bool {
			j, err := runs.Read(store, s)
			return err == nil && j.LastAttempt != nil && j.LastAttempt.Status == status
		}, 3*time.Second, 10*time.Millisecond)
		p := page(true)
		require.Len(t, calls, 1)
		require.Equal(t, call{ep.ID, false, false, true}, <-calls)
		return p
	}
	require.Equal(t, 202, post(first.Version, true))
	success := wait("success")
	require.Equal(t, 1, success.Total)
	require.Equal(t, "redeploy", success.LastSuccess.Trigger)
	require.Equal(t, "operator", success.LastSuccess.Actor)
	require.Equal(t, 409, post(first.Version, true))

	// A Compose success on an unconfirmed target cannot be acknowledged.
	h.StackDeployer = &redeployProbe{apply: func(id portainer.EndpointID, prune, pull, recreate bool) {
		daemon.Store(`{"ID":"changed","Swarm":{"LocalNodeState":"inactive"}}`)
		calls <- call{id, prune, pull, recreate}
	}}
	require.Equal(t, 202, post(success.Version, true))
	failure := wait("failed")
	require.Equal(t, portainer.StackStatusError, failure.Status)
	require.Equal(t, success.LastSuccess.ID, failure.LastSuccess.ID)
	require.False(t, failure.CanRedeploy)
	agent.Close()
	require.Equal(t, 2, page(true).Total)
	require.NoError(t, runs.Delete(store, s))
	require.Empty(t, page(true).Events)
}

func TestFileDeploymentRecoveryAndGrafana(t *testing.T) {
	h, store, s, ep := managedFixture(t)
	ep.Type = portainer.AgentOnDockerEnvironment
	target := logexport.LokiTarget{EnvironmentID: ep.ID, Endpoint: "https://logs.internal", GrafanaURL: "https://grafana.internal", DashboardUID: "logs", DatasourceUID: "loki"}
	h.exports = &logRuntime{search: map[portainer.EndpointID]logexport.LokiTarget{ep.ID: target}}
	for range 12 {
		runs.Record(store, s, runs.New("update", "operator"), "success", "Compose completed")
	}
	runs.Record(store, s, runs.New("redeploy", "operator"), "running", "Applying Compose configuration")
	require.NoError(t, runs.Recover(store))
	j, err := runs.Read(store, s)
	require.NoError(t, err)
	require.Equal(t, "failed", j.LastAttempt.Status)
	require.Equal(t, "success", j.LastSuccess.Status)
	r := httptest.NewRequest(http.MethodGet, "/stacks/1/deployments?offset=10", nil)
	page := func(admin bool) deploymentPage {
		return h.historyPage(r, ep, s, &security.RestrictedRequestContext{IsAdmin: admin}, j)
	}
	p := page(true)
	require.Len(t, p.Events, 3)
	require.Len(t, p.GrafanaLinks, 3)
	link := p.GrafanaLinks[p.Events[0].ID]
	require.Contains(t, link, "var-environment=1")
	require.Contains(t, link, "var-stack=1")
	require.Empty(t, page(false).GrafanaLinks)
	target.TokenFile = "/private/credential"
	h.exports.search[ep.ID] = target
	require.Empty(t, page(true).GrafanaLinks)
	target.TokenFile = ""
	target.EnvironmentID++
	h.exports.search[ep.ID] = target
	require.Empty(t, page(true).GrafanaLinks)
}

func TestOperatorFileRedeployRoute(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"POST", "/api/stacks/1/redeploy", true},
		{"POST", "/api/stacks/1/git/redeploy", false},
		{"PUT", "/api/stacks/1/redeploy", false},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		require.Equal(t, tc.allowed, security.StandaloneRoleAllowsRequest(portainer.StandaloneOperator, r, false))
		require.False(t, security.StandaloneRoleAllowsRequest(portainer.StandaloneReadOnly, r, false))
	}
}

func TestConcurrentUpdateAndDeleteRejectedImmediatelyDuringFileDeploy(t *testing.T) {
	h, store, s, ep := managedFixture(t)
	_, agent := mockDeploymentAgent(t, h, ep)
	defer agent.Close()
	require.NoError(t, store.User().Create(&portainer.User{Username: "first", Role: portainer.StandardUserRole}))
	require.NoError(t, store.User().Create(&portainer.User{ID: 2, Username: "operator", Role: portainer.AdministratorRole}))
	var err error
	h.FileService, err = filesystem.NewService(t.TempDir(), "")
	require.NoError(t, err)

	req := func(method, path, body string) *httptest.ResponseRecorder {
		r := operatorRequest(method, path, body, true)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	w := req(http.MethodGet, "/stacks/1/deployments", "")
	require.Equal(t, http.StatusOK, w.Code)
	var first fileDeploymentPage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &first))

	started := make(chan struct{})
	release := make(chan struct{})
	h.StackDeployer = &redeployProbe{apply: func(portainer.EndpointID, bool, bool, bool) {
		close(started)
		<-release
	}}

	redeployResp := req(http.MethodPost, "/stacks/1/redeploy", fmt.Sprintf(`{"Version":%q}`, first.Version))
	require.Equal(t, http.StatusAccepted, redeployResp.Code, redeployResp.Body.String())

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("background deployment never started")
	}

	// Concurrent update, redeploy, and delete must return 409 immediately via TryLock
	// without blocking until deployment finishes.
	assertImmediate409 := func(name, method, path, body string) {
		t.Helper()
		done := make(chan int, 1)
		go func() {
			done <- req(method, path, body).Code
		}()
		select {
		case code := <-done:
			require.Equal(t, http.StatusConflict, code, name)
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("%s blocked instead of returning immediate 409 Conflict", name)
		}
	}
	assertImmediate409("concurrent update", http.MethodPut, "/stacks/1?endpointId=1", `{"StackFileContent":"services:\n  web:\n    image: alpine:latest\n"}`)
	assertImmediate409("concurrent redeploy", http.MethodPost, "/stacks/1/redeploy", fmt.Sprintf(`{"Version":%q}`, first.Version))
	assertImmediate409("concurrent delete", http.MethodDelete, "/stacks/1?endpointId=1", "")

	close(release)
	require.Eventually(t, func() bool {
		j, err := runs.Read(store, s)
		return err == nil && j.LastAttempt != nil && j.LastAttempt.Status == "success"
	}, 3*time.Second, 15*time.Millisecond)
	live, err := store.Stack().Read(s.ID)
	require.NoError(t, err)
	require.Equal(t, portainer.StackStatusActive, live.Status)
}

func TestWebhookInvokeQueuesInsteadOf409WhileDeploying(t *testing.T) {
	h, store, s, _ := managedFixture(t)
	s.Status = portainer.StackStatusDeploying
	s.AutoUpdate = &portainer.AutoUpdateSettings{Webhook: "11111111-2222-3333-4444-555555555555"}
	require.NoError(t, store.Stack().Update(s.ID, s))

	// A webhook arriving while stack.Status==Deploying must pass through to
	// RedeployFromWebhook (not fail prematurely with 409 before the queue).
	// Pushing a non-matching branch or valid webhook should not return 409 from webhookInvoke.
	r := httptest.NewRequest(http.MethodPost, "/stacks/webhooks/11111111-2222-3333-4444-555555555555", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	require.NotEqual(t, http.StatusConflict, w.Code, "webhookInvoke should not reject Deploying stack before webhookQueue")
}
