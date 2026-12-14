package stacks

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/crypto"
	dc "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/stretchr/testify/require"
)

func TestWebhookPushPayload(t *testing.T) {
	for _, tc := range []struct{ body, ref string }{
		{"", ""}, {"not JSON", ""}, {`{"ref":"refs/heads/main","after":"ignore"}`, "refs/heads/main"},
		{`{"ref":"refs/tags/v2"}`, "refs/tags/v2"}, {`{"ref":42}`, ""},
		{`{"ref":"other"}` + strings.Repeat(" ", 1<<20), ""},
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		req.Header.Set("X-GitHub-Delivery", "demo")
		got, err := readGitPush(req)
		require.NoError(t, err)
		require.Equal(t, tc.ref, got.Ref)
		require.Equal(t, "X-GitHub-Delivery:demo", got.DeliveryID)
	}
}

func mockDeploymentAgent(t *testing.T, h *Handler, ep *portainer.Endpoint) (*atomic.Value, *httptest.Server) {
	t.Helper()
	fips.InitFIPS(false)
	var daemon atomic.Value
	daemon.Store(`{"ID":"host1","Swarm":{"LocalNodeState":"inactive"}}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.45")
			fmt.Fprint(w, "OK")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/info") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, daemon.Load())
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	ss := crypto.NewECDSAService("")
	_, _, err := ss.GenerateKeyPair()
	require.NoError(t, err)
	h.DockerClientFactory = dc.NewClientFactory(ss, nil)
	ep.Type = portainer.AgentOnDockerEnvironment
	ep.URL = "tcp://" + strings.TrimPrefix(server.URL, "http://")
	require.NoError(t, h.DataStore.Endpoint().UpdateEndpoint(ep.ID, ep))
	return &daemon, server
}

func TestAgentReviewSettings(t *testing.T) {
	h, db, s, _, ep := setupGitStackUpdateTest(t, &mockStackGitService{})
	daemon, server := mockDeploymentAgent(t, h, ep)
	s.AutoUpdate = nil
	require.NoError(t, db.Stack().Update(s.ID, s))
	send := func(method, path, body string, admin bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/stacks/100/git/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		user := &portainer.User{ID: 1, Username: "admin", Role: portainer.AdministratorRole}
		r = r.WithContext(security.StoreRestrictedRequestContext(r, &security.RestrictedRequestContext{UserID: 1, User: user, IsAdmin: admin}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	get := func() string { return send(http.MethodGet, "deployments", "", true).Body.String() }
	on := `{"Action":"settings","Enabled":true}`
	off := `{"Action":"settings","Enabled":false}`
	require.Contains(t, get(), `"ApprovalRequired":false`)
	require.Contains(t, get(), `"Agent":true`)
	require.Equal(t, 403, send(http.MethodPost, "review", on, false).Code)
	w := send(http.MethodPost, "review", on, true)
	require.Less(t, w.Code, 300, w.Body.String())
	require.Contains(t, get(), `"ApprovalRequired":true`)
	target := &reviewTarget{stack: s, endpoint: ep}
	before, err := h.reviewFingerprint(t.Context(), target)
	require.NoError(t, err)
	daemon.Store(`{"ID":"host2","Swarm":{"LocalNodeState":"inactive"}}`)
	after, err := h.reviewFingerprint(t.Context(), target)
	require.NoError(t, err)
	require.NotEqual(t, before, after)
	daemon.Store(`{"ID":"host2","Swarm":{"LocalNodeState":"active"}}`)
	require.Equal(t, 409, send(http.MethodPost, "review", on, true).Code)
	server.Close()
	require.Less(t, send(http.MethodPost, "review", off, true).Code, 300)
	require.Equal(t, 409, send(http.MethodPost, "review", on, true).Code)
	require.Contains(t, get(), `"ApprovalRequired":false`)
	for _, typ := range []portainer.EndpointType{portainer.EdgeAgentOnDockerEnvironment, portainer.DockerEnvironment, portainer.AgentOnKubernetesEnvironment} {
		ep.Type = typ
		require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
		require.Contains(t, get(), `"CanReview":false`)
		require.Equal(t, 400, send(http.MethodPost, "review", on, true).Code)
	}
}
