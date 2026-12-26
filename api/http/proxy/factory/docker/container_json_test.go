package docker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContainerDocumentRequiresUniqueMembers(t *testing.T) {
	for _, body := range []string{
		`{"Name":"red","NAME":"blue"}`,
		`{"Labels":{"team":"blue","team":"red"}}`,
		`{"Options":[{"Details":{"Team":"red","\u0074EAM":"blue"}}]}`,
		`{"Tags":[{"K":"one","K":"two"}]}`,
		`{"Tags":[}`,
		`{"Tags":[]} true`,
		`null`,
		`[]`,
		`{"Tags":` + strings.Repeat("[", 140) + strings.Repeat("]", 140) + `}`,
	} {
		for _, path := range []string{"/containers/create", "/v1.51/containers/demo/update"} {
			// No endpoint or Docker client is needed for input validation.
			resp, err := (&Transport{}).ProxyDockerRequest(httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
			require.NoError(t, err)
			require.Equal(t, http.StatusBadRequest, resp.StatusCode, path)
			resp.Body.Close()
		}
	}
}

func TestContainerDocumentTreatsOnlyKnownMapKeysAsCaseSensitive(t *testing.T) {
	const create = "/v1.51/containers/create"
	const update = "/containers/demo/update"
	for _, tc := range []struct {
		path, body string
	}{
		{create, `{"labels":{"maintainer":"one","Maintainer":"two"},"Volumes":{"/data":{},"/Data":{}}}`},
		{create, `{"NetworkingConfig":{"EndpointsConfig":{"web":{"DriverOpts":{"Zone":"1","zone":"2"}},"Web":{}}}}`},
		{create, `{"hostConfig":{"Tmpfs":{"/tmp/cache":"","/tmp/Cache":""},"StorageOpt":{"key":"a","Key":"b"}}}`},
		{create, `{"HostConfig":{"LogConfig":{"Config":{"option":"a","Option":"b"}},"Annotations":{"K":"a","K":"b"}}}`},
		{create, `{"HostConfig":{"Mounts":[{"VolumeOptions":{"Labels":{"tag":"a","Tag":"b"},"DriverConfig":{"Options":{"a":"x","A":"y"}}}}]}}`},
		{update, `{"DeviceRequests":[{"Options":{"theme":"red","Theme":"blue"}}]}`},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		data, err := containerDocument(r)
		require.NoError(t, err, tc.body)
		require.Equal(t, tc.body, string(data))
	}

	for _, tc := range []struct {
		path, body string
	}{
		{create, `{"Labels":{"team":"a","\u0074eam":"b"}}`},
		{create, `{"Volumes":{"/data":{},"/data":{}}}`},
		{create, `{"Labels":{"team":"a"},"labels":{"Team":"b"}}`},
		{create, `{"NetworkingConfig":{"EndpointsConfig":{"web":{"Aliases":[],"aliases":[]}}}}`},
		{create, `{"HostConfig":{"PortBindings":{"80/tcp":[{"HostPort":"8080","hostPort":"8081"}]}}}`},
		{create, `{"FutureExtension":{"Labels":{"team":"a","Team":"b"}}}`},
		{update, `{"DeviceRequests":[{"Options":{},"options":{}}]}`},
		{update, `{"Labels":{"team":"a","Team":"b"}}`},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		_, err := containerDocument(r)
		require.ErrorIs(t, err, errContainerField, tc.body)
	}
}

func TestContainerMapKeysSurvivePolicyRewrite(t *testing.T) {
	host := policyHost{system.Info{ID: t.Name(), NCPU: 4, MemTotal: 8 << 30, OSType: "linux", CPUCfsQuota: true, CPUCfsPeriod: true, MemoryLimit: true}}
	p := portainer.DefaultRuntimeResourcePolicy()
	p.Enabled = true
	a, err := runtimepolicy.Begin(t.Context(), host, p)
	require.NoError(t, err)
	defer a.Close()

	const body = `{"Labels":{"Team":"red","team":"blue"},"Volumes":{"/data":{},"/Data":{}},"HostConfig":{"StorageOpt":{"Zone":"east","zone":"west"}}}`
	r := httptest.NewRequest(http.MethodPost, "/containers/create", strings.NewReader(body))
	require.NoError(t, limitCreate(r, a))
	var actual container.CreateRequest
	require.NoError(t, json.NewDecoder(r.Body).Decode(&actual))
	require.NotNil(t, actual.Config)
	require.NotNil(t, actual.HostConfig)
	require.Equal(t, "red", actual.Labels["Team"])
	require.Equal(t, "blue", actual.Labels["team"])
	require.NotEmpty(t, actual.Labels[runtimepolicy.Label])
	require.Contains(t, actual.Volumes, "/data")
	require.Contains(t, actual.Volumes, "/Data")
	require.Equal(t, map[string]string{"Zone": "east", "zone": "west"}, actual.HostConfig.StorageOpt)
}

func TestContainerDocumentRetainsUnchangedBytes(t *testing.T) {
	const input = `{ "Labels":{"team":"blue"}, "items":[{"Name":"a"},{"name":"b"}], "extra":987654321098765432109 }`
	req := httptest.NewRequest("POST", "/containers/create", strings.NewReader(input))
	for range 2 {
		data, err := containerDocument(req)
		require.NoError(t, err)
		require.Equal(t, input, string(data))
	}
	require.NoError(t, clearCopiedReservation(req))
	actual, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, input, string(actual))
	// Reject an oversized body before buffering.
	req = httptest.NewRequest("POST", "/containers/create", strings.NewReader("{}"))
	req.ContentLength = maxContainerJSON + 1
	_, err = containerDocument(req)
	require.ErrorIs(t, err, errContainerSize)
}

type policyHost struct{ info system.Info }

func (h policyHost) Info(context.Context) (system.Info, error) { return h.info, nil }
func (h policyHost) ContainerList(context.Context, container.ListOptions) ([]container.Summary, error) {
	return nil, nil
}

func TestCreateWritesMatchingQuotaAndPeriod(t *testing.T) {
	host := policyHost{system.Info{ID: t.Name(), NCPU: 4, MemTotal: 8 << 30, OSType: "linux", CPUCfsQuota: true, CPUCfsPeriod: true, MemoryLimit: true}}
	p := portainer.DefaultRuntimeResourcePolicy()
	p.Enabled = true
	for _, tc := range []struct {
		input         string
		period, quota int64
	}{
		{`{"HostConfig":{"CpuQuota":50000}}`, 100000, 50000},
		{`{"HostConfig":{"cpuperiod":200000}}`, 200000, 160000},
		{`{"HostConfig":{"NanoCpus":250000000}}`, 0, 0},
	} {
		a, err := runtimepolicy.Begin(t.Context(), host, p)
		require.NoError(t, err)
		r := httptest.NewRequest("POST", "/containers/create", strings.NewReader(tc.input))
		err = limitCreate(r, a)
		if err != nil {
			a.Close()
			t.Fatal(err)
		}
		cpu, ram := runtimepolicy.PendingDeployments(host.info.ID)
		assert.Positive(t, cpu)
		assert.Positive(t, ram)
		release, ok := runtimepolicy.TryLockHost(host.info.ID)
		if assert.True(t, ok, "a slow Docker create must not block the sampler") {
			release()
		}
		a.Close()
		cpu, ram = runtimepolicy.PendingDeployments(host.info.ID)
		require.Zero(t, cpu)
		require.Zero(t, ram)
		var actual struct{ HostConfig map[string]int64 }
		require.NoError(t, json.NewDecoder(r.Body).Decode(&actual))
		require.Contains(t, actual.HostConfig, "CpuPeriod")
		require.NotContains(t, actual.HostConfig, "cpuperiod")
		require.Equal(t, tc.period, actual.HostConfig["CpuPeriod"])
		require.Equal(t, tc.quota, actual.HostConfig["CpuQuota"])
	}
}

func TestNoInspectionForNonLimitUpdates(t *testing.T) {
	_, db := datastore.MustNewTestStore(t, true, false)
	policy := portainer.DefaultRuntimeResourcePolicy()
	for _, enabled := range []bool{false, true} {
		policy.Enabled = enabled
		require.NoError(t, db.Settings().UpdateSettings(&portainer.Settings{RuntimeResourcePolicy: &policy}))
		tr := Transport{endpoint: &portainer.Endpoint{Type: portainer.DockerEnvironment}, dataStore: db}
		const data = `{"RestartPolicy":{"Name":"unless-stopped"},"Memory":0}`
		req := httptest.NewRequest(http.MethodPost, "/containers/app/update", strings.NewReader(data))
		a, err := tr.prepareRuntimeRequest(req)
		require.NoError(t, err)
		require.Nil(t, a)
		actual, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, data, string(actual))
	}
}

func TestAdoptedManualUpdates(t *testing.T) {
	host := t.Name()
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	p.Rules = []runtimepolicy.Rule{{Scope: "stack", Target: "example", Priority: "normal", Adopt: true}}
	held := map[string]runtimepolicy.Adopted{"app": {CPU: 1e9, Memory: 512 << 20, MaxCPU: 500e6, MaxMemory: 256 << 20}}
	runtimepolicy.SetHostGate(host, p, time.Now(), "normal", 8000, held, false)
	t.Cleanup(func() { runtimepolicy.RemoveGate(host) })
	cur := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "app", Name: "/app", HostConfig: &container.HostConfig{Resources: container.Resources{CPUQuota: 100000, CPUPeriod: 100000, Memory: 512 << 20, MemorySwap: 512 << 20}}},
		Config:            &container.Config{Labels: map[string]string{"com.docker.compose.project": "example"}},
	}
	for _, change := range []container.Resources{{Memory: 768 << 20}, {NanoCPUs: 2e9}, {CPUQuota: 125000}, {CPUPeriod: 80000}, {MemoryReservation: 768 << 20}} {
		limited, err := runtimepolicy.CheckHostUpdate(host, cur, &change)
		require.True(t, limited)
		require.Error(t, err)
	}
	// Existing limits above the desired ceiling can come down gradually.
	allowed := container.Resources{Memory: 400 << 20, CPUQuota: 90000}
	limited, err := runtimepolicy.CheckHostUpdate(host, cur, &allowed)
	require.NoError(t, err)
	require.True(t, limited)
	require.Equal(t, allowed.Memory, allowed.MemorySwap)
	require.EqualValues(t, 100000, allowed.CPUPeriod)
	cur.HostConfig.Resources = container.Resources{}
	for _, change := range []container.Resources{{Memory: 128 << 20}, {NanoCPUs: 800000000}} {
		limited, err = runtimepolicy.CheckHostUpdate(host, cur, &change)
		require.True(t, limited)
		require.Error(t, err)
	}
	limited, err = runtimepolicy.CheckHostUpdate(host, cur, &container.Resources{NanoCPUs: 500000000})
	require.True(t, limited)
	require.NoError(t, err)
	// Check the rule during warm-up even before any measurement is published.
	runtimepolicy.SetGate(host, p, time.Time{}, "unavailable", 0)
	limited, err = runtimepolicy.CheckHostUpdate(host, cur, &container.Resources{Memory: 600 << 20})
	require.True(t, limited)
	require.Error(t, err)
	cur.Config.Labels = nil
	limited, err = runtimepolicy.CheckHostUpdate(host, cur, &container.Resources{Memory: 600 << 20})
	require.False(t, limited)
	require.NoError(t, err)
}

func TestContainerUpdateReleasesLockAndNormalizesPeriod(t *testing.T) {
	_, db := datastore.MustNewTestStore(t, true, false)
	require.NoError(t, db.Settings().UpdateSettings(&portainer.Settings{}))
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "static"
	runtimepolicy.SetHostGate(t.Name(), p, time.Now(), "normal", 9000, map[string]runtimepolicy.Adopted{"abc": {CPU: 500e6, Memory: 512 << 20}}, false)
	t.Cleanup(func() { runtimepolicy.RemoveGate(t.Name()) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/v1.51") {
		case "/_ping":
			w.Header().Set("API-Version", "1.51")
		case "/info":
			_ = json.NewEncoder(w).Encode(system.Info{ID: t.Name()})
		case "/containers/retained/json":
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: "old", Name: "/retained", HostConfig: &container.HostConfig{Resources: container.Resources{NanoCPUs: 100000000, Memory: 256 << 20}}},
				Config:            &container.Config{Labels: map[string]string{runtimepolicy.Label: "100000000:268435456:0"}},
			})
		case "/containers/app/json":
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: "abc", Name: "/app", HostConfig: &container.HostConfig{Resources: container.Resources{CPUQuota: 50000, CPUPeriod: 100000, Memory: 512 << 20}}},
				Config:            &container.Config{},
			})
		case "/containers/app/update":
			data, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"CpuPeriod":100000,"CpuQuota":40000,"Extra":true}`, string(data))
			_, _ = io.WriteString(w, `{"Warnings":[]}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(server.URL, "http://")}
	tr := &Transport{endpoint: ep, dataStore: db, dockerClientFactory: dockerclient.NewClientFactory(nil, nil), HTTPTransport: &http.Transport{}}
	for _, tc := range []struct {
		body string
		want int
	}{{`{"Memory":1073741824}`, 409}, {`{"cpuquota":40000,"Extra":true}`, 200}} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		req := httptest.NewRequest(http.MethodPost, server.URL+"/v1.51/containers/app/update", strings.NewReader(tc.body))
		req.RequestURI = ""
		resp, err := tr.executeDockerRequest(req.WithContext(ctx))
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, tc.want, resp.StatusCode)
		release, err := runtimepolicy.LockHost(ctx, t.Name())
		require.NoError(t, err)
		release()
		cancel()
	}

	// Policy was previously active only for this environment. Both global
	// and host limits are off now, but its allocation label remains valid.
	runtimepolicy.RememberManagedHost(t.Name())
	runtimepolicy.RemoveGate(t.Name())
	req := httptest.NewRequest(http.MethodPost, server.URL+"/v1.51/containers/retained/update", strings.NewReader(`{"Memory":536870912}`))
	req.RequestURI = ""
	resp, err := tr.executeDockerRequest(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusConflict, resp.StatusCode)
}
