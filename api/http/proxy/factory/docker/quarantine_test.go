package docker

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	sigtest "github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/require"
)

func TestQuarantineProxySharesAliasesAfterPolicyOff(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{}))
	daemon := t.Name()
	runtimepolicy.SetQuarantines(daemon, []runtimepolicy.Quarantine{{ID: "locked-full", Name: "billing-api-1", Stack: "billing", Service: "api"}})
	t.Cleanup(func() { runtimepolicy.SetQuarantines(daemon, nil) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch path := strings.TrimPrefix(r.URL.Path, "/v1.51"); path {
		case "/_ping":
			w.Header().Set("API-Version", "1.51")
		case "/info":
			_ = json.NewEncoder(w).Encode(system.Info{ID: daemon, OSType: "linux"})
		case "/containers/locked/json", "/containers/billing-api-1/json", "/containers/sibling/json":
			id, name := "locked-full", "/billing-api-1"
			if path == "/containers/sibling/json" {
				id, name = "sibling-full", "/billing-api-2"
			}
			_ = json.NewEncoder(w).Encode(container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: id, Name: name, HostConfig: &container.HostConfig{}}, Config: &container.Config{}})
		case "/containers/sibling-full/start", "/containers/locked/stop", "/containers/locked/kill", "/containers/locked/start":
			if path == "/containers/locked/start" && runtimepolicy.IsQuarantined(daemon, "locked-full") {
				t.Error("started quarantined workload")
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected Docker mutation %s", path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	sig := sigtest.NewSignatureService(t)
	post := func(kind portainer.EndpointType, path, body string, want int) {
		t.Helper()
		ep := &portainer.Endpoint{Type: kind, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
		tr := &Transport{endpoint: ep, dataStore: store, dockerClientFactory: dockerclient.NewClientFactory(sig, nil), signatureService: sig, HTTPTransport: &http.Transport{}}
		req := httptest.NewRequest(http.MethodPost, srv.URL+"/v1.51/containers/"+path, strings.NewReader(body))
		if body == "" {
			req.Body = http.NoBody
		}
		req.RequestURI = ""
		res, err := tr.executeDockerRequest(req)
		require.NoError(t, err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, want, res.StatusCode, string(data))
		if want == http.StatusConflict {
			require.Contains(t, string(data), "quarantined")
		}
	}
	for _, kind := range []portainer.EndpointType{portainer.DockerEnvironment, portainer.AgentOnDockerEnvironment} {
		for _, path := range []string{"locked/start", "locked/restart", "locked/unpause", "billing-api-1/start", "locked/rename?name=new", "sibling/rename?name=billing-api-1"} {
			post(kind, path, "", http.StatusConflict)
		}
		post(kind, "locked/update", `{"RestartPolicy":{"Name":"always"}}`, http.StatusConflict)
		post(kind, "locked/update", `{"Memory":104857600}`, http.StatusConflict)
		post(kind, "create?name=billing-api-1", `{"Image":"test"}`, http.StatusConflict)
		post(kind, "create", `{"Image":"test","Labels":{"com.docker.compose.project":"billing","com.docker.compose.service":"api"}}`, http.StatusConflict)
		post(kind, "locked/stop", "", http.StatusNoContent)
		post(kind, "locked/kill", "", http.StatusNoContent)
		post(kind, "sibling/start", "", http.StatusNoContent)
	}
	runtimepolicy.SetQuarantines(daemon, nil)
	post(portainer.DockerEnvironment, "locked/start", "", http.StatusNoContent)
}
