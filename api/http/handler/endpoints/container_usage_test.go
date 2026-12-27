package endpoints

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/apikey"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/datastore"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	rm "github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/http/proxy"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/internal/testhelpers"
	"github.com/portainer/portainer/api/jwt"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/portainer/portainer/pkg/fips"

	"github.com/docker/docker/api/types/system"
	"github.com/stretchr/testify/require"
)

// fakeDocker serves a Docker API with two running containers on a unix socket.
func fakeDocker(t *testing.T, diskUsage <-chan struct{}) string {
	t.Helper()
	// Unix socket paths are short, so the calling test needs a short name.
	socket := filesystem.JoinPaths(t.TempDir(), "sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)

	ids := []string{fmt.Sprintf("%064x", 1), fmt.Sprintf("%064x", 2)}
	var mu sync.Mutex
	readings := map[string]int{}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if i := strings.Index(path, "/containers/"); i > 0 {
			path = path[i:]
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(path, "/containers/json"):
			_, _ = fmt.Fprintf(w, `[{"Id":"%s","State":"running"},{"Id":"%s","State":"running"}]`, ids[0], ids[1])
		case strings.HasSuffix(path, "/_ping"):
			w.Header().Set("API-Version", "1.51")
		case strings.HasSuffix(path, "/info"):
			_, _ = w.Write([]byte(`{"ID":"docker","OSType":"linux","NCPU":4,"MemTotal":1000000}`))
		case strings.HasSuffix(path, "/system/df"):
			<-diskUsage
			_, _ = fmt.Fprintf(w, `{"Containers":[{"Id":"%s","SizeRw":10},{"Id":"%s","SizeRw":20}],"Volumes":[{"Name":"data","UsageData":{"Size":30}}]}`, ids[0], ids[1])
		case strings.HasSuffix(path, "/stats"):
			mu.Lock()
			readings[path]++
			n := readings[path]
			mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"read":"%s","cpu_stats":{"cpu_usage":{"total_usage":%d},"system_cpu_usage":%d,"online_cpus":4},"memory_stats":{"usage":500,"limit":1000}}`, time.Now().UTC().Format(time.RFC3339Nano), n*100, n*1000)
		case strings.HasSuffix(path, "/json"):
			id := strings.Split(path, "/")[2]
			_, _ = fmt.Fprintf(w, `{"Id":"%s","State":{"Running":true,"StartedAt":"2024-01-01T00:00:00Z"},"Config":{"Env":["SECRET=hidden"]},"HostConfig":{},"Mounts":[{"Type":"volume","Name":"data","Destination":"/data","RW":true}]}`, id)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return "unix://" + socket
}

// Every container is returned without waiting for slow size computations.
func TestContainersMetrics(t *testing.T) {
	fips.InitFIPS(false)
	release := make(chan struct{})
	url := fakeDocker(t, release)

	_, store := datastore.MustNewTestStore(t, true, true)
	require.NoError(t, store.Endpoint().Create(&portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment, URL: url}))
	handler := NewHandler(testhelpers.NewTestRequestBouncer())
	handler.DataStore = store
	handler.ProxyManager = proxy.NewManager(nil)
	handler.ProxyManager.NewProxyFactory(store, nil, nil, nil, nil, nil, nil, nil, nil)

	get := func() (rm.ContainerUsages, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/endpoints/1/containers/metrics", nil)
		r = r.WithContext(security.StoreTokenData(r, &portainer.TokenData{ID: 1, Role: portainer.AdministratorRole}))
		r = r.WithContext(security.StoreRestrictedRequestContext(r, &security.RestrictedRequestContext{IsAdmin: true, UserID: 1}))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var usages rm.ContainerUsages
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &usages))
		return usages, w.Body.String()
	}

	started := time.Now()
	first, body := get()
	// Sizes are still being computed: everything else is returned meanwhile.
	require.Less(t, time.Since(started), 5*time.Second)
	require.True(t, first.StoragePending)
	require.Len(t, first.Containers, 2)
	require.NotContains(t, body, "hidden")
	for _, usage := range first.Containers {
		require.InDelta(t, 0.4, *usage.CPU.Used, 0.001)
		require.InDelta(t, 500, *usage.Memory.Used, 0.001)
		require.Nil(t, usage.WritableLayer.Used)
		require.Nil(t, usage.Mounts[0].Data.Used)
		require.NotContains(t, usage.Notes, "Storage data unavailable")
	}

	close(release)
	require.Eventually(t, func() bool {
		next, _ := get()
		usage := next.Containers[fmt.Sprintf("%064x", 2)]
		return !next.StoragePending && usage.WritableLayer.Used != nil && *usage.WritableLayer.Used == 20 &&
			usage.Mounts[0].Data.Used != nil && *usage.Mounts[0].Data.Used == 30
	}, 5*time.Second, 50*time.Millisecond)
}

// A custom role limits every container on its own, and its changes apply at once.
func TestContainersMetricsFollowsCustomRole(t *testing.T) {
	fips.InitFIPS(false)
	release := make(chan struct{})
	close(release)
	url := fakeDocker(t, release)
	first, second := fmt.Sprintf("%064x", 1), fmt.Sprintf("%064x", 2)

	_, store := datastore.MustNewTestStore(t, true, true)
	require.NoError(t, store.Endpoint().Create(&portainer.Endpoint{ID: 1, GroupID: 1, Type: portainer.DockerEnvironment, URL: url}))
	require.NoError(t, store.Snapshot().Create(&portainer.Snapshot{EndpointID: 1, Docker: &portainer.DockerSnapshot{
		SnapshotRaw: portainer.DockerSnapshotRaw{Info: system.Info{ID: "docker", OSType: "linux"}},
	}}))
	user := &portainer.User{ID: 2, Username: "viewer", Role: portainer.StandardUserRole}
	require.NoError(t, store.User().Create(user))
	require.NoError(t, store.TeamMembership().Create(&portainer.TeamMembership{ID: 1, UserID: user.ID, TeamID: 4}))

	revision := 0
	apply := func(permissions string, resources ...portainer.AccessResource) {
		t.Helper()
		revision++
		role := portainer.AccessRole{ID: 3, Name: "role", Enabled: true, Scope: "selected", Permissions: strings.Fields(permissions), Resources: resources}
		domain := &portainer.AccessDomain{ID: 1, Endpoints: []portainer.EndpointID{1}, DaemonID: "docker", Mode: "enforced", Assignments: map[portainer.TeamID]int{4: 3}, Roles: []portainer.AccessRole{role}}
		require.NoError(t, store.UpdateTx(func(tx dataservices.DataStoreTx) error {
			return authorization.SaveAccessState(tx, &portainer.AccessState{Revision: revision, Domains: map[portainer.EndpointID]*portainer.AccessDomain{1: domain}})
		}))
	}

	jwtService, err := jwt.NewService("1h", store)
	require.NoError(t, err)
	token, _, err := jwtService.GenerateToken(&portainer.TokenData{ID: user.ID, Username: user.Username, Role: user.Role})
	require.NoError(t, err)
	handler := NewHandler(security.NewRequestBouncer(t.Context(), store, jwtService, apikey.NewAPIKeyService(store.APIKeyRepository(), store.User())))
	handler.DataStore = store
	handler.ProxyManager = proxy.NewManager(nil)
	handler.ProxyManager.NewProxyFactory(store, nil, nil, dockerclient.NewClientFactory(nil, nil), nil, nil, nil, nil, nil)

	get := func(status int) rm.ContainerUsages {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/endpoints/1/containers/metrics", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "hidden")
		var usages rm.ContainerUsages
		if status == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &usages))
		}
		return usages
	}
	permissions := "environment.view containers.view metrics.view"
	one, two := portainer.AccessResource{Kind: "container", ID: first}, portainer.AccessResource{Kind: "container", ID: second}

	apply(permissions, one, two)
	usages := get(http.StatusOK)
	require.Len(t, usages.Containers, 2)
	require.NotNil(t, usages.Containers[second].Memory.Used)
	// Custom roles cannot list the disk usage of the whole host.
	require.False(t, usages.StoragePending)
	require.Contains(t, usages.Containers[first].Notes, "Storage data unavailable")

	// Seen but not measured, even right after it was measured.
	two.Permissions = []string{"containers.view"}
	apply(permissions, one, two)
	usages = get(http.StatusOK)
	require.Len(t, usages.Containers, 2)
	require.NotNil(t, usages.Containers[first].Memory.Used)
	require.Nil(t, usages.Containers[second].Memory.Used)

	apply(permissions, two)
	usages = get(http.StatusOK)
	require.Len(t, usages.Containers, 1)
	require.Contains(t, usages.Containers, second)

	apply("environment.view containers.view", one)
	get(http.StatusForbidden)
}

func TestSamplerReadsEachContainerOnItsNode(t *testing.T) {
	var mu sync.Mutex
	targets := map[string]string{}
	m := &metricsReader{key: "u", cache: rm.NewCache(), r: httptest.NewRequest("GET", "/", nil), proxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.Split(r.URL.Path, "/")[2]
		mu.Lock()
		targets[id] = r.Header.Get("X-PortainerAgent-Target")
		mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"Id":"%s","State":{"Running":false}}`, id)
	})}

	samples := collectSamples(context.Background(), m, []containerRef{{id: "a", node: "one"}, {id: "b", node: "two"}}, sampleSet{})

	require.Len(t, samples, 2)
	require.Equal(t, map[string]string{"a": "one", "b": "two"}, targets)
	require.Empty(t, m.target)
}
