package docker

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/api/http/security"
	sigtest "github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimePolicySharedAcrossDockerAndAgent(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	p := portainer.DefaultRuntimeResourcePolicy()
	p.Enabled = true
	p.HostCPUPercent = p.CPUPercent // room for exactly one full-sized allocation
	p.LogSizeMiB = 10
	require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{RuntimeResourcePolicy: &p}))
	var mu sync.Mutex
	var seen []string
	var existing []container.Summary
	info := system.Info{ID: t.Name(), NCPU: 4, MemTotal: 10000 << 20, OSType: "linux", CPUCfsPeriod: true, CPUCfsQuota: true,
		MemoryLimit: true, SwapLimit: true, LoggingDriver: "json-file"}
	var actual struct {
		HostConfig container.HostConfig
		Labels     map[string]string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "HEAD" {
			w.Header().Set("API-Version", "1.51")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/v1.51")
		switch path {
		case "/info":
			_ = json.NewEncoder(w).Encode(info)
		case "/containers/json":
			assert.NotEmpty(t, r.URL.Query().Get("all"))
			assert.Contains(t, r.URL.Query().Get("filters"), runtimepolicy.Label)
			_ = json.NewEncoder(w).Encode(existing)
		case "/containers/create":
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.Equal(t, int64(len(body)), r.ContentLength)
			seen = append(seen, string(body))
			assert.NoError(t, json.Unmarshal(body, &actual))
			existing = append(existing, container.Summary{ID: "app", Labels: actual.Labels})
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"Id":"app","Warnings":[]}`)
		case "/containers/app/json":
			_ = json.NewEncoder(w).Encode(container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "app", HostConfig: &actual.HostConfig}, Config: &container.Config{Labels: actual.Labels}})
		case "/containers/app/update":
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			seen = append(seen, string(body))
			_, _ = io.WriteString(w, `{"Warnings":[]}`)
		default:
			t.Errorf("unexpected Docker request %s %s", r.Method, path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	sig := sigtest.NewSignatureService(t)
	newProxy := func(kind portainer.EndpointType) *Transport {
		ep := &portainer.Endpoint{Type: kind, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
		require.NoError(t, store.Endpoint().Create(ep))
		return &Transport{dataStore: store, endpoint: ep, dockerClientFactory: dockerclient.NewClientFactory(sig, nil), signatureService: sig, HTTPTransport: &http.Transport{}}
	}
	local, agent := newProxy(portainer.DockerEnvironment), newProxy(portainer.AgentOnDockerEnvironment)
	const raw = `{"Image":"sample","labels":{"team":"blue"},"hostconfig":{"FutureField":987654321012345678,"OtherConfig":["one","two"]},"Extra":true}`
	post := func(tr *Transport, path, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, srv.URL+"/v1.51/containers/"+path, strings.NewReader(body))
		req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 1, Role: portainer.AdministratorRole}))
		req.RequestURI = ""
		response, err := tr.proxyContainerRequest(req, "/containers/"+path)
		if !assert.NoError(t, err) || !assert.NotNil(t, response) {
			return 0, ""
		}
		defer response.Body.Close()
		b, err := io.ReadAll(response.Body)
		assert.NoError(t, err)
		return response.StatusCode, string(b)
	}
	statuses := make(chan int, 2)
	for _, tr := range []*Transport{local, agent} {
		go func() {
			status, body := post(tr, "create", raw)
			if status == 409 {
				assert.Contains(t, body, "CPU budget exceeded")
			}
			statuses <- status
		}()
	}
	require.ElementsMatch(t, []int{201, 409}, []int{<-statuses, <-statuses})
	mu.Lock()
	assert.Len(t, seen, 1)
	if len(seen) > 0 {
		assert.Contains(t, seen[0], `"FutureField":987654321012345678`)
		assert.Contains(t, seen[0], `"OtherConfig":["one","two"]`)
		assert.Contains(t, seen[0], `"Extra":true`)
	}
	assert.Equal(t, "blue", actual.Labels["team"])
	assert.NotEmpty(t, actual.Labels[runtimepolicy.Label])
	assert.Equal(t, int64(800000000), actual.HostConfig.NanoCPUs)
	assert.Equal(t, int64(1000<<20), actual.HostConfig.Memory)
	assert.Equal(t, "3", actual.HostConfig.LogConfig.Config["max-file"])
	mu.Unlock()
	code, msg := post(agent, "app/update", `{"Memory":2097152000}`)
	require.Equal(t, 409, code, msg)
	code, msg = post(local, "app/update", `{"Memory":268435456,"MemorySwap":-1,"OtherOption":true}`)
	require.Equal(t, 200, code, msg)
	p.Enabled = false
	require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{RuntimeResourcePolicy: &p}))
	code, msg = post(local, "app/update", `{"NanoCpus":1000000000}`)
	require.Equal(t, 409, code, msg, "a disabled policy must not invalidate a retained allocation")
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 2)
	require.JSONEq(t, `{"Memory":268435456,"MemorySwap":268435456,"OtherOption":true}`, seen[1])
}

func TestDisabledRuntimePolicyLeavesRequestsAlone(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{}))
	tr := &Transport{endpoint: &portainer.Endpoint{Type: portainer.DockerEnvironment}, dataStore: store}
	for _, path := range []string{"create", "existing/update", "existing/start"} {
		const raw = `{"Image":"app"}`
		req := httptest.NewRequest(http.MethodPost, "/v1.51/containers/"+path, strings.NewReader(raw))
		admission, err := tr.prepareRuntimeRequest(req)
		require.NoError(t, err)
		require.Nil(t, admission)
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, raw, string(body))
	}
}

func TestDisabledRuntimePolicyDuplicateDropsPriorAllocation(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	p := portainer.DefaultRuntimeResourcePolicy()
	require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{RuntimeResourcePolicy: &p}))
	tr := &Transport{endpoint: &portainer.Endpoint{Type: portainer.DockerEnvironment}, dataStore: store}
	req := httptest.NewRequest(http.MethodPost, "/containers/create", strings.NewReader(`{"Image":"app","Labels":{"`+runtimepolicy.Label+`":"1000000000:123:0","app":"a"}}`))
	admission, err := tr.prepareRuntimeRequest(req)
	require.NoError(t, err)
	require.Nil(t, admission)
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"Image":"app","Labels":{"app":"a"}}`, string(body))
}

// No global Settings limits are required to protect either alias. Exercise the
// real Docker client, policy middleware and HTTP forwarding including Commit.
func TestRuntimeGateServerAndAgentWithoutGlobalPolicy(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{}))
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	p.Rules = []runtimepolicy.Rule{{Scope: "container", Target: "app", Priority: "low", MaxCPUPercent: 5}}
	when := time.Now()
	runtimepolicy.SetGate(t.Name(), p, when, "normal", 3500)
	t.Cleanup(func() { runtimepolicy.RemoveGate(t.Name()) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/v1.51") {
		case "/_ping":
			w.Header().Set("API-Version", "1.51")
		case "/info":
			_ = json.NewEncoder(w).Encode(system.Info{ID: t.Name(), OSType: "linux", NCPU: 4, MemTotal: 10000 << 20, CPUCfsQuota: true, CPUCfsPeriod: true, MemoryLimit: true})
		case "/containers/json":
			_, _ = io.WriteString(w, "[]")
		case "/containers/create":
			var v struct {
				HostConfig container.HostConfig
				Labels     map[string]string
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&v))
			assert.EqualValues(t, 200_000_000, v.HostConfig.NanoCPUs)
			assert.EqualValues(t, 1000<<20, v.HostConfig.Memory)
			assert.NotEmpty(t, v.Labels[runtimepolicy.Label])
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	sig := sigtest.NewSignatureService(t)
	request := func(kind portainer.EndpointType, path string, want int, message string) {
		ep := &portainer.Endpoint{Type: kind, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
		tr := &Transport{endpoint: ep, dataStore: store, dockerClientFactory: dockerclient.NewClientFactory(sig, nil), signatureService: sig, HTTPTransport: &http.Transport{}}
		r := httptest.NewRequest(http.MethodPost, srv.URL+"/v1.51"+path, strings.NewReader(`{"Image":"sample"}`))
		r.RequestURI = ""
		response, err := tr.executeDockerRequest(r)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		require.Equal(t, want, response.StatusCode, string(body))
		require.Contains(t, string(body), message)
	}
	request(portainer.DockerEnvironment, "/containers/create?name=app", 201, "")
	request(portainer.AgentOnDockerEnvironment, "/containers/create?name=app", 409, "minimum available")
	request(portainer.AgentOnDockerEnvironment, "/build", 409, "managed Compose builder")
	runtimepolicy.SetGate(t.Name(), p, time.Now(), "critical", 9000)
	request(portainer.DockerEnvironment, "/containers/create?name=app", 409, "critical")
}

func TestObserveTracksCreateWithoutChangingLimits(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{}))
	id := t.Name()
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "observe"
	runtimepolicy.SetGate(id, p, time.Now(), "normal", 3000)
	t.Cleanup(func() { runtimepolicy.RemoveGate(id) })
	const raw = `{"Image":"sample","HostConfig":{"Memory":104857600},"Labels":{"app":"web"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/v1.51") {
		case "/_ping":
			w.Header().Set("API-Version", "1.51")
		case "/info":
			_ = json.NewEncoder(w).Encode(system.Info{ID: id, OSType: "linux"})
		case "/containers/create":
			assert.True(t, runtimepolicy.WaitingForDeployments(id, time.Now()))
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, raw, string(body))
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	sig := sigtest.NewSignatureService(t)
	for _, kind := range []portainer.EndpointType{portainer.DockerEnvironment, portainer.AgentOnDockerEnvironment} {
		ep := &portainer.Endpoint{Type: kind, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
		tr := &Transport{endpoint: ep, dataStore: store, dockerClientFactory: dockerclient.NewClientFactory(sig, nil), signatureService: sig, HTTPTransport: &http.Transport{}}
		r := httptest.NewRequest(http.MethodPost, srv.URL+"/v1.51/containers/create", strings.NewReader(raw))
		r.RequestURI = ""
		before := time.Now()
		response, err := tr.executeDockerRequest(r)
		require.NoError(t, err)
		response.Body.Close()
		require.Equal(t, http.StatusCreated, response.StatusCode)
		require.True(t, runtimepolicy.WaitingForDeployments(id, before))
		require.False(t, runtimepolicy.WaitingForDeployments(id, time.Now().Add(time.Second)))
	}
}
