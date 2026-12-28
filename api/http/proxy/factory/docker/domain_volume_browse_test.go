package docker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

// The environment setting applies to a custom role that grants volume browsing.
func TestDomainVolumeBrowserFollowsEnvironmentSetting(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.Settings().UpdateSettings(&p.Settings{}))
	info := system.Info{ID: "linux-test", OSType: "linux"}
	var browsed int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch path := strings.TrimPrefix(r.URL.Path, "/v1.51"); path {
		case "/_ping":
			w.Header().Set("API-Version", "1.51")
		case "/info":
			_ = json.NewEncoder(w).Encode(info)
		case "/volumes/data":
			_ = json.NewEncoder(w).Encode(map[string]any{"Name": "data", "Driver": "local"})
		case "/v2/browse/ls":
			browsed++
			_, _ = w.Write([]byte("[]"))
		default:
			t.Errorf("unexpected daemon call %s %s", r.Method, path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	ep := &p.Endpoint{ID: 1, Type: p.AgentOnDockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
	require.NoError(t, store.Endpoint().Create(ep))
	require.NoError(t, store.Snapshot().Create(&p.Snapshot{EndpointID: ep.ID, Docker: &p.DockerSnapshot{SnapshotRaw: p.DockerSnapshotRaw{Info: info}}}))
	require.NoError(t, store.TeamMembership().Create(&p.TeamMembership{UserID: 2, TeamID: 4, Role: p.TeamMember}))
	role := p.AccessRole{ID: 3, Name: "files", Enabled: true, Scope: "selected",
		Permissions: strings.Fields("environment.view volumes.view volumes.browse"),
		Resources:   []p.AccessResource{{Kind: "volume", ID: "data", EndpointID: ep.ID}}}
	domain := &p.AccessDomain{ID: ep.ID, Endpoints: []p.EndpointID{ep.ID}, Mode: "enforced", Roles: []p.AccessRole{role}, Assignments: map[p.TeamID]int{4: 3}, DaemonID: info.ID}
	require.NoError(t, authorization.SaveAccessState(store, &p.AccessState{Revision: 1, Domains: map[p.EndpointID]*p.AccessDomain{domain.ID: domain}}))

	sig := sigtest.NewSignatureService(t)
	proxy := &Transport{dataStore: store, endpoint: ep, dockerClientFactory: dockerclient.NewClientFactory(sig, nil), signatureService: sig, HTTPTransport: &http.Transport{}}
	browse := func(status int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, srv.URL+"/v1.51/v2/browse/ls?volumeID=data&path=/", nil)
		r.RequestURI = ""
		r = r.WithContext(security.StoreTokenData(r, &p.TokenData{ID: 2, Role: p.StandardUserRole}))
		resp, err := proxy.ProxyDockerRequest(r)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, status, resp.StatusCode)
	}

	browse(http.StatusForbidden)
	require.Zero(t, browsed)

	ep.SecuritySettings.AllowVolumeBrowserForRegularUsers = true
	require.NoError(t, store.Endpoint().UpdateEndpoint(ep.ID, ep))
	browse(http.StatusOK)
	require.Equal(t, 1, browsed)
}
