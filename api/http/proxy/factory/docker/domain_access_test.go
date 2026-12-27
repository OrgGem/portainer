package docker

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/docker/docker/api/types/system"
	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/pkg/authorization"
	sigtest "github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/require"
)

func TestDomainProxyLocalAgentScopedContainer(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.Settings().UpdateSettings(&p.Settings{}))
	info := system.Info{ID: "linux-test", OSType: "linux"}
	visible, hidden := strings.Repeat("a", 64), strings.Repeat("b", 64)
	labels := map[string]string{"com.docker.compose.project": "app", "com.docker.compose.service": "web"}
	other := map[string]string{"com.docker.compose.project": "app", "com.docker.compose.service": "db", "io.portainer.accesscontrol.public": "true"}
	var restarts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/v1.51")
		out := json.NewEncoder(w)
		switch path {
		case "/_ping":
			w.Header().Set("API-Version", "1.51")
		case "/info":
			_ = out.Encode(info)
		case "/containers/json":
			_ = out.Encode([]any{map[string]any{"Id": visible, "Labels": labels}, map[string]any{"Id": hidden, "Labels": other}})
		case "/containers/web/json", "/containers/" + visible + "/json":
			_ = out.Encode(map[string]any{"Id": visible, "Config": map[string]any{"Labels": labels}, "HostConfig": map[string]any{}})
		case "/containers/db/json", "/containers/" + hidden + "/json":
			_ = out.Encode(map[string]any{"Id": hidden, "Config": map[string]any{"Labels": other}})
		case "/containers/" + visible + "/restart":
			restarts.Add(1)
			w.WriteHeader(204)
		case "/containers/" + visible + "/logs":
			_, _ = io.WriteString(w, "app")
		case "/images/json":
			_, _ = io.WriteString(w, `[{"Id":"allowed"},{"Id":"denied"}]`)
		case "/networks":
			_, _ = io.WriteString(w, `[{"Id":"allowed","Containers":{"hidden":{}}},{"Id":"denied","Name":"bridge","Driver":"bridge"}]`)
		default:
			t.Errorf("unexpected daemon call %s %s", r.Method, path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	sig := sigtest.NewSignatureService(t)
	create := func(kind p.EndpointType) *Transport {
		ep := &p.Endpoint{ID: p.EndpointID(kind), Type: kind, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
		require.NoError(t, store.Endpoint().Create(ep))
		require.NoError(t, store.Snapshot().Create(&p.Snapshot{EndpointID: ep.ID, Docker: &p.DockerSnapshot{SnapshotRaw: p.DockerSnapshotRaw{Info: info}}}))
		return &Transport{dataStore: store, endpoint: ep, dockerClientFactory: dockerclient.NewClientFactory(sig, nil), signatureService: sig, HTTPTransport: &http.Transport{}}
	}
	local, agent := create(p.DockerEnvironment), create(p.AgentOnDockerEnvironment)
	stack := &p.Stack{ID: 1, EndpointID: local.endpoint.ID, Type: p.DockerComposeStack, Name: "app", ProjectPath: t.TempDir(), EntryPoint: "compose.yml"}
	require.NoError(t, os.WriteFile(filepath.Join(stack.ProjectPath, stack.EntryPoint), []byte("services:\n  web: {}\n  db: {}\n"), 0600))
	require.NoError(t, store.Stack().Create(stack))
	member := &p.TeamMembership{UserID: 2, TeamID: 4, Role: p.TeamMember}
	require.NoError(t, store.TeamMembership().Create(member))
	role := p.AccessRole{ID: 3, Name: "operator", Enabled: true, Scope: "selected", Permissions: strings.Fields("environment.view containers.view containers.inspect containers.logs containers.restart images.view networks.view"), Resources: []p.AccessResource{
		{Kind: "service", ID: "1", EndpointID: local.endpoint.ID, Service: "web"}, {Kind: "image", ID: "allowed"}, {Kind: "network", ID: "allowed"},
	}}
	domain := &p.AccessDomain{ID: local.endpoint.ID, Endpoints: []p.EndpointID{local.endpoint.ID, agent.endpoint.ID}, Mode: "enforced", Roles: []p.AccessRole{role}, Assignments: map[p.TeamID]int{4: 3}, DaemonID: info.ID}
	require.NoError(t, authorization.SaveAccessState(store, &p.AccessState{Revision: 1, Domains: map[p.EndpointID]*p.AccessDomain{domain.ID: domain}}))
	send := func(proxy *Transport, method, path string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, srv.URL+"/v1.51"+path, nil)
		r.RequestURI = ""
		r = r.WithContext(security.StoreTokenData(r, &p.TokenData{ID: 2, Role: p.StandardUserRole}))
		resp, err := proxy.ProxyDockerRequest(r)
		require.NoError(t, err, path)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, status, resp.StatusCode, path+" "+string(body))
		return string(body)
	}
	for _, proxy := range []*Transport{local, agent} {
		list := send(proxy, "GET", "/containers/json", 200)
		require.Contains(t, list, visible)
		require.NotContains(t, list, hidden)
		send(proxy, "GET", "/containers/web/json", 200)
		send(proxy, "GET", "/containers/db/json", 403)
		require.Equal(t, "app", send(proxy, "GET", "/containers/web/logs", 200))
		send(proxy, "GET", "/containers/db/logs", 403)
		send(proxy, "POST", "/containers/web/restart", 204)
		send(proxy, "POST", "/containers/db/restart", 403)
		send(proxy, "POST", "/containers/web/kill", 403)
		send(proxy, "GET", "/events", 403)
		send(proxy, "GET", "/containers/web/archive", 403)
		require.JSONEq(t, `[{"Id":"allowed"}]`, send(proxy, "GET", "/images/json", 200))
		require.JSONEq(t, `[{"Id":"allowed"}]`, send(proxy, "GET", "/networks", 200))
	}
	require.EqualValues(t, 2, restarts.Load())
	require.NoError(t, store.TeamMembership().Delete(member.ID))
	send(agent, "POST", "/containers/web/restart", 403)
	send(local, "GET", "/containers/json", 403)
}
