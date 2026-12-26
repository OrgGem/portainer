package docker

import (
	"encoding/json"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	sigtest "github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestManualGrowthSharedByLocalAndAgent(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{}))
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	at := time.Now()
	runtimepolicy.SetGate(t.Name(), p, at, "normal", 2400)
	t.Cleanup(func() { runtimepolicy.RemoveGate(t.Name()) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch path := strings.TrimPrefix(r.URL.Path, "/v1.51"); path {
		case "/_ping":
			w.Header().Set("API-Version", "1.51")
		case "/info":
			_ = json.NewEncoder(w).Encode(system.Info{ID: t.Name(), NCPU: 4, MemTotal: 10000 << 20, OSType: "linux", CPUCfsQuota: true, CPUCfsPeriod: true, MemoryLimit: true, SwapLimit: true})
		case "/containers/a/json", "/containers/b/json":
			id := strings.Split(path, "/")[2]
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: id, Name: "/" + id, HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 128 << 20, MemorySwap: 128 << 20, NanoCPUs: 250000000}}},
				Config:            &container.Config{Labels: map[string]string{runtimepolicy.Label: "800000000:536870912:0"}},
			})
		case "/containers/a/update":
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"Memory":402653184,"MemorySwap":402653184}`, string(body))
			_, _ = io.WriteString(w, `{"Warnings":[]}`)
		default:
			t.Errorf("unexpected Docker request %s", path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	sig := sigtest.NewSignatureService(t)
	post := func(kind portainer.EndpointType, id, body string, want int) {
		ep := &portainer.Endpoint{Type: kind, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
		tr := &Transport{endpoint: ep, dataStore: store, dockerClientFactory: dockerclient.NewClientFactory(sig, nil), signatureService: sig, HTTPTransport: &http.Transport{}}
		req := httptest.NewRequest(http.MethodPost, srv.URL+"/v1.51/containers/"+id+"/update", strings.NewReader(body))
		req.RequestURI = ""
		res, err := tr.executeDockerRequest(req)
		require.NoError(t, err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, want, res.StatusCode, string(data))
	}
	// 400 MiB above the 20 percent reserve. The first update consumes 256.
	post(portainer.DockerEnvironment, "a", `{"Memory":402653184}`, 200)
	require.EqualValues(t, 256<<20, runtimepolicy.PendingMemory(t.Name(), at))
	post(portainer.AgentOnDockerEnvironment, "b", `{"Memory":402653184}`, 409)
	require.EqualValues(t, 256<<20, runtimepolicy.PendingMemory(t.Name(), at))
	// A fresh sample may arrive before the application uses the new cap.
	runtimepolicy.SetGate(t.Name(), p, time.Now(), "normal", 4000)
	post(portainer.AgentOnDockerEnvironment, "b", `{"Memory":402653184}`, 409)
	runtimepolicy.SetGate(t.Name(), p, time.Now(), "critical", 128)
	post(portainer.DockerEnvironment, "b", `{"NanoCpus":500000000}`, 409)
	post(portainer.AgentOnDockerEnvironment, "b", `{"Memory":268435456}`, 409)
}

func TestObserveTracksLimitUpdateWithoutRewriting(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{}))
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "observe"
	runtimepolicy.SetGate(t.Name(), p, time.Now(), "critical", 128)
	t.Cleanup(func() { runtimepolicy.RemoveGate(t.Name()) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/v1.51") {
		case "/_ping":
			w.Header().Set("API-Version", "1.51")
		case "/info":
			_ = json.NewEncoder(w).Encode(system.Info{ID: t.Name()})
		default:
			t.Errorf("unexpected request in Observe Only %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
	tr := &Transport{endpoint: ep, dataStore: store, dockerClientFactory: dockerclient.NewClientFactory(nil, nil)}
	const body = `{"Memory":402653184, "Extra": true}`
	req := httptest.NewRequest(http.MethodPost, srv.URL+"/v1.51/containers/app/update", strings.NewReader(body))
	hold, err := tr.prepareRuntimeRequest(req)
	require.NoError(t, err)
	require.True(t, hold.TrackingOnly())
	defer hold.Close()
	data, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, body, string(data))
	release, ok := runtimepolicy.TryLockHost(t.Name())
	require.True(t, ok, "Observe Only does not hold the deployment lock across Docker calls")
	release()
	p.Mode = "hybrid"
	before := time.Now()
	runtimepolicy.SetGate(t.Name(), p, time.Time{}, "unavailable", 0)
	require.True(t, runtimepolicy.WaitingForDeployments(t.Name(), before))
	hold.Commit()
	hold.Close()
	require.True(t, runtimepolicy.WaitingForDeployments(t.Name(), before))
	require.False(t, runtimepolicy.WaitingForDeployments(t.Name(), time.Now().Add(time.Second)))
}
