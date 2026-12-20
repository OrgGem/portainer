package docker

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/internal/authorization"
	sigtest "github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const mkdirRoute = "/v2/browse/mkdir"

func TestVolumeDirectoryProxy(t *testing.T) {
	valid := "volumeID=data&parent=%2Fapp&path=logs%2FMay+2026"
	for _, tc := range []struct {
		name                    string
		kind                    portainer.EndpointType
		agentStatus, wantStatus int
	}{
		{"Docker Agent", portainer.AgentOnDockerEnvironment, 204, 204},
		{"Edge Agent", portainer.EdgeAgentOnDockerEnvironment, 204, 204},
		{"existing file", portainer.AgentOnDockerEnvironment, 409, 409},
		{"older Agent", portainer.AgentOnDockerEnvironment, 404, 501},
		{"unrecognized method on older Agent", portainer.AgentOnDockerEnvironment, 405, 501},
		{"missing parent", portainer.AgentOnDockerEnvironment, 404, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, mkdirRoute, r.URL.Path)
				assert.Equal(t, "worker-2", r.Header.Get(portainer.PortainerAgentTargetHeader))
				assert.NotEmpty(t, r.Header.Get(portainer.PortainerAgentSignatureHeader))
				assert.Equal(t, url.Values{"volumeID": {"data"}, "parent": {"/app"}, "path": {"logs/May 2026"}}, r.URL.Query())
				if tc.agentStatus == http.StatusNotFound && tc.wantStatus == http.StatusNotImplemented {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(tc.agentStatus)
			}))
			defer agent.Close()
			tr := &Transport{
				endpoint:             &portainer.Endpoint{Type: tc.kind},
				HTTPTransport:        &http.Transport{},
				dockerID:             "daemon",
				signatureService:     sigtest.NewSignatureService(t),
				reverseTunnelService: &noopReverseTunnelService{},
			}
			r := httptest.NewRequest(http.MethodPost, agent.URL+mkdirRoute+"?"+valid, nil)
			r.Header.Set(portainer.PortainerAgentTargetHeader, "worker-2")
			r = r.WithContext(security.StoreTokenData(r, &portainer.TokenData{Role: portainer.AdministratorRole}))
			resp, err := tr.proxyDockerRequest(r, false)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, tc.wantStatus, resp.StatusCode)
		})
	}
}

func TestVolumeDirectoryRejectsInvalidRequestsBeforeForwarding(t *testing.T) {
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid request forwarded to Agent: %s", r.URL)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer agent.Close()
	tr := &Transport{endpoint: &portainer.Endpoint{Type: portainer.AgentOnDockerEnvironment}, HTTPTransport: &http.Transport{}, dockerID: "daemon"}
	check := func(method, query string, status int) {
		t.Helper()
		r := httptest.NewRequest(method, agent.URL+mkdirRoute+"?"+query, nil)
		r = r.WithContext(security.StoreTokenData(r, &portainer.TokenData{Role: portainer.AdministratorRole}))
		resp, err := tr.proxyAgentRequest(r, mkdirRoute)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, status, resp.StatusCode, query)
	}
	valid := "volumeID=data&parent=/&path=foo/bar"
	for _, query := range []string{
		"parent=/&path=foo", "volumeID=&parent=/&path=foo", "volumeID=../data&parent=/&path=foo",
		"volumeID=data&path=foo", "volumeID=data&parent=/", "volumeID=data&parent=/&path=",
		valid + "&volumeID=other", valid + "&path=other", valid + "&parent=/other", valid + "&extra=path",
		"volumeID=data&parent=/app/..&path=x", "volumeID=data&parent=/&path=/absolute",
		"volumeID=data&parent=/&path=x/%2e%2e/y", "volumeID=data&parent=/&path=x%5Cy",
	} {
		check(http.MethodPost, query, http.StatusBadRequest)
	}
	check(http.MethodGet, valid, http.StatusMethodNotAllowed)
	tr.endpoint.Type = portainer.DockerEnvironment
	check(http.MethodPost, valid, http.StatusBadRequest)
}

func TestVolumeDirectoryEnforcesVolumeAccess(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{
		ID: 1, Type: portainer.AgentOnDockerEnvironment,
		UserAccessPolicies: portainer.UserAccessPolicies{
			2: {RoleID: 1},
			3: {StandaloneRole: portainer.StandaloneOperator},
			4: {StandaloneRole: portainer.StandaloneEnvironmentAdmin},
		},
	}
	require.NoError(t, ds.Endpoint().Create(ep))
	require.NoError(t, ds.ResourceControl().Create(authorization.NewPrivateResourceControl("data_daemon", portainer.VolumeResourceControl, 2)))
	require.NoError(t, ds.ResourceControl().Create(authorization.NewPrivateResourceControl("other_daemon", portainer.VolumeResourceControl, 1)))
	var calls atomic.Int32
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer agent.Close()
	tr := &Transport{endpoint: ep, dataStore: ds, HTTPTransport: &http.Transport{}, dockerID: "daemon", signatureService: sigtest.NewSignatureService(t)}
	check := func(user portainer.UserID, volume string, status int) {
		t.Helper()
		calls.Store(0)
		r := httptest.NewRequest(http.MethodPost, agent.URL+mkdirRoute+"?volumeID="+volume+"&parent=/&path=a/b", nil)
		r = r.WithContext(security.StoreTokenData(r, &portainer.TokenData{ID: user, Role: portainer.StandardUserRole}))
		resp, err := tr.proxyDockerRequest(r, false)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, status, resp.StatusCode)
		if status == http.StatusNoContent {
			require.EqualValues(t, 1, calls.Load())
		} else {
			require.Zero(t, calls.Load())
		}
	}
	check(2, "data", http.StatusForbidden)
	ep.SecuritySettings.AllowVolumeBrowserForRegularUsers = true
	require.NoError(t, ds.Endpoint().UpdateEndpoint(ep.ID, ep))
	check(2, "data", http.StatusNoContent)
	check(2, "other", http.StatusForbidden)
	check(3, "data", http.StatusForbidden)
	check(4, "data", http.StatusNoContent)
	check(4, "portainer-vector-1-config", http.StatusForbidden)
}
