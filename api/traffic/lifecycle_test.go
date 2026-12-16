package traffic

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/traffic/protocol"
	"github.com/stretchr/testify/require"
)

type mockDocker struct {
	mu              sync.Mutex
	hostID          string
	containers      map[string]*mockContainer
	networks        map[string]string // name -> id
	removedVolumes  []string
	removedIDs      []string
	events          []string
	nextSeq         int
	helperReport    protocol.Report
	waitBlockOnRole string
	waitBlockCount  int
	waitCalls       int
	listContainers  []container.Summary
	inspectNotFound map[string]bool
	haproxyBinary   []byte
}

type mockContainer struct {
	id           string
	image        string
	user         string
	labels       map[string]string
	mounts       []container.MountPoint
	portBindings map[string][]map[string]string
	networkMode  string
	capAdd       []string
	networks     map[string]*network.EndpointSettings
	running      bool
}

func newMockDocker() *mockDocker {
	return &mockDocker{
		hostID:          "host-test-1",
		containers:      map[string]*mockContainer{},
		networks:        map[string]string{},
		inspectNotFound: map[string]bool{},
		helperReport:    protocol.Report{Version: 1, Reload: "ok"},
		haproxyBinary:   []byte("fake-haproxy-binary-3.4.9"),
	}
}

func (m *mockDocker) server(t *testing.T) (*httptest.Server, *client.Client) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(m.serveHTTP))
	t.Cleanup(srv.Close)
	cli, err := client.NewClientWithOpts(client.WithHost(srv.URL), client.WithVersion("1.45"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return srv, cli
}

func writeDockerStream(w http.ResponseWriter, payload []byte) {
	hdr := make([]byte, 8)
	hdr[0] = 1 // stdout
	binary.BigEndian.PutUint32(hdr[4:], uint32(len(payload)))
	w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(hdr)
	_, _ = w.Write(payload)
}

func (m *mockDocker) serveHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if idx := strings.Index(path, "/v1."); idx == 0 {
		if slash := strings.Index(path[1:], "/"); slash >= 0 {
			path = path[1+slash:]
		}
	}

	switch {
	case r.Method == http.MethodGet && path == "/info":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ID":     m.hostID,
			"OSType": "linux",
			"Swarm":  map[string]any{"LocalNodeState": "inactive"},
		})
		return

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/images/") && strings.HasSuffix(path, "/json"):
		ref := strings.TrimSuffix(strings.TrimPrefix(path, "/images/"), "/json")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": "sha256:" + strings.ReplaceAll(ref, "/", "_"),
			"Os": "linux",
		})
		return

	case r.Method == http.MethodGet && path == "/containers/json":
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.listContainers != nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(m.listContainers)
			return
		}
		var labelFilters []string
		if raw := r.URL.Query().Get("filters"); raw != "" {
			var parsed map[string]map[string]bool
			if json.Unmarshal([]byte(raw), &parsed) == nil {
				for k := range parsed["label"] {
					labelFilters = append(labelFilters, k)
				}
			}
		}
		var out []container.Summary
		for _, c := range m.containers {
			matched := true
			for _, lf := range labelFilters {
				k, v, ok := strings.Cut(lf, "=")
				if ok && c.labels[k] != v {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
			out = append(out, container.Summary{
				ID:     c.id,
				Image:  c.image,
				Labels: c.labels,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
		return

	case r.Method == http.MethodPost && path == "/containers/create":
		var body struct {
			Image      string
			User       string
			Labels     map[string]string
			HostConfig struct {
				NetworkMode  string
				CapAdd       []string
				Mounts       []struct {
					Source   string
					Target   string
					ReadOnly bool
				}
				PortBindings map[string][]map[string]string
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		m.nextSeq++
		role := body.Labels["io.portainer.traffic.role"]
		id := fmt.Sprintf("ctr-%s-%d", role, m.nextSeq)
		var mounts []container.MountPoint
		for _, mt := range body.HostConfig.Mounts {
			mounts = append(mounts, container.MountPoint{
				Name:        mt.Source,
				Destination: mt.Target,
				RW:          !mt.ReadOnly,
			})
		}
		m.containers[id] = &mockContainer{
			id:           id,
			image:        body.Image,
			user:         body.User,
			labels:       body.Labels,
			mounts:       mounts,
			portBindings: body.HostConfig.PortBindings,
			networkMode:  body.HostConfig.NetworkMode,
			capAdd:       body.HostConfig.CapAdd,
			networks:     map[string]*network.EndpointSettings{},
		}
		m.events = append(m.events, "create:"+role+":"+id)
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": id})
		return

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/start"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/start")
		m.mu.Lock()
		if c, ok := m.containers[id]; ok {
			c.running = true
			m.events = append(m.events, "start:"+c.labels["io.portainer.traffic.role"]+":"+id)
		}
		m.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/wait"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/wait")
		m.mu.Lock()
		c := m.containers[id]
		role := ""
		if c != nil {
			role = c.labels["io.portainer.traffic.role"]
		}
		m.waitCalls++
		shouldBlock := m.waitBlockOnRole != "" && role == m.waitBlockOnRole && (m.waitBlockCount == 0 || m.waitCalls >= m.waitBlockCount)
		m.mu.Unlock()
		if shouldBlock {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"StatusCode": 0})
		return

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/logs"):
		m.mu.Lock()
		rep := m.helperReport
		m.mu.Unlock()
		payload, _ := json.Marshal(rep)
		writeDockerStream(w, payload)
		return

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/archive"):
		statJSON, _ := json.Marshal(map[string]any{"name": "haproxy", "size": len(m.haproxyBinary), "mode": 0755})
		w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString(statJSON))
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		_ = tw.WriteHeader(&tar.Header{Name: "haproxy", Mode: 0755, Size: int64(len(m.haproxyBinary))})
		_, _ = tw.Write(m.haproxyBinary)
		_ = tw.Close()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
		return

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/json"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/json")
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.inspectNotFound[id] {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "No such container: " + id})
			return
		}
		c, ok := m.containers[id]
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "No such container: " + id})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id":    c.id,
			"Image": c.image,
			"State": map[string]any{"Running": c.running, "Restarting": false},
			"Config": map[string]any{
				"Image":  c.image,
				"Labels": c.labels,
			},
			"HostConfig": map[string]any{
				"NetworkMode":  c.networkMode,
				"PortBindings": c.portBindings,
			},
			"Mounts": c.mounts,
			"NetworkSettings": map[string]any{
				"Networks": c.networks,
			},
		})
		return

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/containers/"):
		id := strings.TrimPrefix(path, "/containers/")
		m.mu.Lock()
		delete(m.containers, id)
		m.removedIDs = append(m.removedIDs, id)
		m.events = append(m.events, "remove:"+id)
		m.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/volumes/"):
		name := strings.TrimPrefix(path, "/volumes/")
		m.mu.Lock()
		m.removedVolumes = append(m.removedVolumes, name)
		m.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/networks/"):
		name := strings.TrimPrefix(path, "/networks/")
		m.mu.Lock()
		netID, ok := m.networks[name]
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "network " + name + " not found"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": netID, "Name": name})
		return

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/networks/") && strings.HasSuffix(path, "/connect"):
		netID := strings.TrimSuffix(strings.TrimPrefix(path, "/networks/"), "/connect")
		var body struct {
			Container string
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		if c, ok := m.containers[body.Container]; ok {
			c.networks[netID] = &network.EndpointSettings{NetworkID: netID}
		}
		m.events = append(m.events, "connect:"+netID+":"+body.Container)
		m.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		return

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/networks/") && strings.HasSuffix(path, "/disconnect"):
		w.WriteHeader(http.StatusOK)
		return
	}

	http.NotFound(w, r)
}

func TestRouteTargetRequirementsMatrix(t *testing.T) {
	tests := []struct {
		name        string
		route       Route
		needPrimary bool
		needCanary  bool
	}{
		{
			name:        "Normal",
			route:       Route{Source: "1/1/web"},
			needPrimary: true,
			needCanary:  false,
		},
		{
			name:        "Canary 50%",
			route:       Route{Source: "1/1/web", Canary: "1/1/next", CanaryPercent: 50},
			needPrimary: true,
			needCanary:  true,
		},
		{
			name:        "Drain Canary 0%",
			route:       Route{Source: "1/1/web", Canary: "1/1/next", CanaryPercent: 0},
			needPrimary: true,
			needCanary:  false,
		},
		{
			name:        "Drain Primary 100%",
			route:       Route{Source: "1/1/web", Canary: "1/1/next", CanaryPercent: 100},
			needPrimary: false,
			needCanary:  true,
		},
		{
			name:        "Maintenance 503",
			route:       Route{Source: "1/1/web", Canary: "1/1/next", CanaryPercent: 50, Maintenance: true},
			needPrimary: false,
			needCanary:  false,
		},
		{
			name:        "Disabled",
			route:       Route{Source: "1/1/web", Disabled: true},
			needPrimary: false,
			needCanary:  false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, c := routeTargetRequirements(tc.route)
			require.Equal(t, tc.needPrimary, p)
			require.Equal(t, tc.needCanary, c)
		})
	}
}

// Mandatory Test #3: HAProxy Maintenance (503) succeeds when all backends are down.
func TestMaintenanceRouteAllowedWhenAllBackendsDown(t *testing.T) {
	md := newMockDocker()
	_, cli := md.server(t)
	md.containers["proxy-1"] = &mockContainer{
		id:       "proxy-1",
		networks: map[string]*network.EndpointSettings{},
	}

	e := engine{Client: cli, Context: t.Context()}
	p := Pair{Proxy: "proxy-1"}
	route := Route{
		Host:        "app.example",
		Path:        "/",
		Source:      "1/100/web",
		Port:        8080,
		Balance:     "roundrobin",
		Timeout:     30,
		Window:      10,
		Maintenance: true,
	}

	// Case 1: Ingress network does not exist and zero replicas running.
	require.NoError(t, e.connect(p, []Route{route}, nil, false))

	// Case 2: Ingress network exists while all backend containers are down -> attaches cleanly.
	netName := ingressNetwork("1/100")
	md.networks[netName] = "net-stack-1"
	require.NoError(t, e.connect(p, []Route{route}, nil, false))
	require.Contains(t, md.events, "connect:net-stack-1:proxy-1")
}

// Mandatory Test #4: Canary rollback/drain with missing replicas and recovery with downed service.
func TestCanaryDrainAndGatewayRecoveryWithMissingReplicas(t *testing.T) {
	md := newMockDocker()
	_, cli := md.server(t)
	md.containers["proxy-1"] = &mockContainer{
		id:       "proxy-1",
		networks: map[string]*network.EndpointSettings{},
	}
	netName := ingressNetwork("2/200")
	md.networks[netName] = "net-stack-2"

	e := engine{Client: cli, Context: t.Context()}
	p := Pair{Proxy: "proxy-1"}
	base := Route{
		Host:       "shop.example",
		Path:       "/",
		Source:     "2/200/web",
		Canary:     "2/200/web-v2",
		Port:       8080,
		CanaryPort: 8080,
		Balance:    "roundrobin",
		Timeout:    30,
		Window:     10,
	}

	primaryReady := []Source{{ID: "2/200/web", NetworkID: "net-stack-2", Ready: true, Replicas: 1}}
	canaryReady := []Source{{ID: "2/200/web-v2", NetworkID: "net-stack-2", Ready: true, Replicas: 1}}

	// Drain Canary (0%) succeeds when canary has 0 replicas (rollback to primary).
	drainCanary := base
	drainCanary.CanaryPercent = 0
	require.NoError(t, e.connect(p, []Route{drainCanary}, primaryReady, false))

	// Drain Primary (100%) succeeds when primary has 0 replicas (full cutover to canary).
	drainPrimary := base
	drainPrimary.CanaryPercent = 100
	require.NoError(t, e.connect(p, []Route{drainPrimary}, canaryReady, false))

	// Active 50% Canary rejects when canary has 0 replicas.
	activeCanary := base
	activeCanary.CanaryPercent = 50
	require.ErrorContains(t, e.connect(p, []Route{activeCanary}, primaryReady, false), "2/200/web-v2")

	// Normal route rejects new apply when primary is down, but gateway recovery (replace) succeeds!
	normal := Route{Host: "shop.example", Path: "/", Source: "2/200/web", Port: 8080, Balance: "roundrobin", Timeout: 30, Window: 10}
	require.ErrorContains(t, e.connect(p, []Route{normal}, nil, false), "2/200/web")
	require.NoError(t, e.connect(p, []Route{normal}, nil, true))
}

// Mandatory Test #5: HAProxy install/replace timeout runs detached cleanup and preserves archive history.
func TestInstallAndReplaceTimeoutCleanupPreservesArchiveHistory(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{ID: 3, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"}
	require.NoError(t, ds.Endpoint().Create(ep))

	md := newMockDocker()
	_, cli := md.server(t)

	// Pre-populate archived gateway history from a previous uninstall.
	priorArchive := []Revision{{Number: 9, Marker: "archived-rev-9"}}
	require.NoError(t, ds.Connection().UpdateObject(portainer.TrafficBucket, []byte("archive/"+md.hostID), priorArchive))

	// Step 1: Run preflight first to obtain valid proof.
	gw := Gateway{Address: "10.10.0.10", Port: 8080}
	preView, err := Execute(t.Context(), ds, ep, cli, Request{
		Action:  "preflight",
		HostID:  md.hostID,
		Gateway: gw,
	}, 1)
	require.NoError(t, err)
	require.Equal(t, 0, preView.Generation, "preflight must not increment generation")

	// Step 2: Simulate timeout during install's final helper verification wait (2nd helper call: init=1, verify=2).
	md.mu.Lock()
	md.waitCalls = 0
	md.waitBlockOnRole = "helper"
	md.waitBlockCount = 2
	md.removedVolumes = nil
	md.removedIDs = nil
	md.mu.Unlock()

	timeoutCtx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
	defer cancel()

	_, err = Execute(timeoutCtx, ds, ep, cli, Request{
		Action:     "install",
		HostID:     md.hostID,
		Generation: preView.Generation,
		Gateway:    gw,
		Verified:   preView.Pair,
	}, 1)
	require.Error(t, err)

	// Verify cleanupDetached succeeded despite expired caller context: containers & all 3 volumes removed.
	md.mu.Lock()
	remainingContainers := len(md.containers)
	removedVols := append([]string(nil), md.removedVolumes...)
	md.mu.Unlock()
	require.Equal(t, 0, remainingContainers, "detached cleanup should remove staged containers after timeout")
	require.GreaterOrEqual(t, len(removedVols), 3, "detached cleanup should remove all 3 gateway volumes")

	// Verify state is cleared and prior archive/<HostID> history was NOT overwritten!
	stateAfter, err := load(ds.Connection(), ep.ID)
	require.NoError(t, err)
	require.Empty(t, stateAfter.Pair.Token)

	var archived []Revision
	require.NoError(t, ds.Connection().GetObject(portainer.TrafficBucket, []byte("archive/"+md.hostID), &archived))
	require.Equal(t, priorArchive, archived, "failed install must preserve existing archive history")

	// Step 3: Verify replace() timeout also runs detached cleanup and leaves old stopped gateway intact.
	oldPair := Pair{
		Gateway: gw,
		Token:   uuid.NewString(),
		Proxy:   "old-proxy",
		API:     "old-api",
		ProxyID: "sha256:orggem_portainer-haproxy:3.4.9",
		APIID:   "sha256:orggem_portainer-dpa:3.4.9",
		Helper:  "sha256:orggem_traffic-helper:1",
	}
	md.mu.Lock()
	md.containers[oldPair.Proxy] = &mockContainer{id: oldPair.Proxy, labels: map[string]string{owner: oldPair.Token}, running: false}
	md.containers[oldPair.API] = &mockContainer{id: oldPair.API, labels: map[string]string{owner: oldPair.Token}, running: false}
	md.waitCalls = 0
	md.waitBlockOnRole = "helper"
	md.waitBlockCount = 2
	md.removedVolumes = nil
	md.mu.Unlock()

	st := State{
		HostID:  md.hostID,
		Status:  "Stopped",
		Pair:    oldPair,
		Applied: Revision{Number: 2, Marker: uuid.NewString()},
	}
	require.NoError(t, (engine{Client: cli, Context: t.Context(), ds: ds, ep: ep}).store(&st, false))

	replaceCtx, cancelReplace := context.WithTimeout(t.Context(), 120*time.Millisecond)
	defer cancelReplace()

	newPair := oldPair
	newPair.Token = uuid.NewString()
	newPair.Proxy = ""
	newPair.API = ""
	v := View{State: st}
	err = (engine{Client: cli, Context: replaceCtx, ds: ds, ep: ep}).replace(&v, newPair)
	require.Error(t, err)

	// Old containers remain untouched; new pair's containers/volumes were removed and Retiring cleared.
	md.mu.Lock()
	_, hasOldProxy := md.containers[oldPair.Proxy]
	_, hasOldAPI := md.containers[oldPair.API]
	totalAfterReplace := len(md.containers)
	md.mu.Unlock()
	require.True(t, hasOldProxy)
	require.True(t, hasOldAPI)
	require.Equal(t, 2, totalAfterReplace, "new staged containers must be cleaned up on replace timeout")

	saved, err := load(ds.Connection(), ep.ID)
	require.NoError(t, err)
	require.Nil(t, saved.Retiring)
	require.Equal(t, oldPair.Token, saved.Pair.Token)
}

// M4: replace() connects ingress networks BEFORE starting the new proxy and refreshes v.Health.
func TestReplaceConnectsIngressBeforeStartingProxyAndRefreshesHealth(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{ID: 4, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"}
	require.NoError(t, ds.Endpoint().Create(ep))

	md := newMockDocker()
	_, cli := md.server(t)

	gw := Gateway{Address: "10.20.0.5", Port: 8080}
	route := Route{Host: "api.example", Path: "/", Source: "5/500/api", Port: 8080, Balance: "roundrobin", Timeout: 30, Window: 10}
	md.helperReport = protocol.Report{
		Version: 7,
		Health: map[string]protocol.Backend{
			backend(route): {Healthy: 2, Sessions: 5},
		},
	}
	netName := ingressNetwork("5/500")
	md.networks[netName] = "net-ingress-5"

	oldPair := Pair{
		Gateway: gw,
		Token:   uuid.NewString(),
		Proxy:   "old-proxy-4",
		API:     "old-api-4",
		ProxyID: "sha256:proxy",
		APIID:   "sha256:api",
		Helper:  "sha256:helper",
	}
	md.containers[oldPair.Proxy] = &mockContainer{id: oldPair.Proxy, labels: map[string]string{owner: oldPair.Token}, running: false}
	md.containers[oldPair.API] = &mockContainer{id: oldPair.API, labels: map[string]string{owner: oldPair.Token}, running: false}

	st := State{
		HostID:  md.hostID,
		Status:  "Stopped",
		Pair:    oldPair,
		Applied: Revision{Number: 1, Marker: uuid.NewString(), Routes: []Route{route}},
	}
	e := engine{Client: cli, Context: t.Context(), ds: ds, ep: ep}
	require.NoError(t, e.store(&st, false))

	newPair := oldPair
	newPair.Token = uuid.NewString()
	newPair.Proxy = ""
	newPair.API = ""
	v := View{
		State:   st,
		Sources: []Source{{ID: "5/500/api", NetworkID: "net-ingress-5", Ready: true, Replicas: 2}},
	}
	require.NoError(t, e.replace(&v, newPair))

	// Verify NetworkConnect ran strictly BEFORE ContainerStart on the new proxy container.
	connectIdx, startIdx := -1, -1
	for i, ev := range md.events {
		if strings.HasPrefix(ev, "connect:net-ingress-5:") && connectIdx < 0 {
			connectIdx = i
		}
		if strings.HasPrefix(ev, "start:proxy:") && startIdx < 0 {
			startIdx = i
		}
	}
	require.GreaterOrEqual(t, connectIdx, 0, "expected ingress network connect")
	require.GreaterOrEqual(t, startIdx, 0, "expected proxy start")
	require.Less(t, connectIdx, startIdx, "ingress network must be connected before starting proxy container")

	// Verify v.Health is refreshed from report and maps cleanly without double-mapping.
	require.Equal(t, 2, v.Health[backend(route)].Healthy)
	v.MapHealth()
	require.Equal(t, 2, v.Health[route.Host+route.Path].Healthy)
	require.Equal(t, uint64(5), v.Health[route.Host+route.Path].Sessions)
}

// M5: preview and preflight must not increment Generation.
func TestPreviewAndPreflightDoNotIncrementGeneration(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{ID: 5, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"}
	require.NoError(t, ds.Endpoint().Create(ep))

	md := newMockDocker()
	_, cli := md.server(t)

	// 1. Preflight on uninstalled gateway keeps Generation == 0 and install succeeds with returned Generation.
	gw := Gateway{Address: "10.30.0.5", Port: 8080}
	pre, err := Execute(t.Context(), ds, ep, cli, Request{Action: "preflight", HostID: md.hostID, Gateway: gw}, 1)
	require.NoError(t, err)
	require.Equal(t, 0, pre.Generation)

	inst, err := Execute(t.Context(), ds, ep, cli, Request{
		Action:     "install",
		HostID:     md.hostID,
		Generation: pre.Generation,
		Gateway:    gw,
		Verified:   pre.Pair,
	}, 1)
	require.NoError(t, err)
	require.Equal(t, 1, inst.Generation)

	// 2. Preview on installed gateway preserves Generation == 1.
	prev, err := Execute(t.Context(), ds, ep, cli, Request{
		Action:     "preview",
		HostID:     md.hostID,
		Generation: inst.Generation,
		Routes:     []Route{{Host: "demo.example", Path: "/", Source: "1/1/web", Port: 8080, Balance: "roundrobin", Timeout: 30, Window: 10}},
	}, 1)
	require.NoError(t, err)
	require.Equal(t, 1, prev.Generation, "preview must not bump generation")
	require.NotEmpty(t, prev.Preview)

	stored, err := load(ds.Connection(), ep.ID)
	require.NoError(t, err)
	require.Equal(t, 1, stored.Generation)
}

// L4: sources() skips transient 404 NotFound containers during ContainerInspect.
func TestSourcesToleratesTransientNotFoundContainer(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{ID: 6, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"}
	require.NoError(t, ds.Endpoint().Create(ep))
	stack := &portainer.Stack{ID: 9, Name: "blog", EndpointID: ep.ID, Type: portainer.DockerComposeStack, CreationDate: 900}
	require.NoError(t, ds.Stack().Create(stack))

	netName := ingressNetwork("9/900")
	svcAlias := alias("9/900/web")
	md := newMockDocker()
	md.listContainers = []container.Summary{
		{
			ID: "gone-container",
			Labels: map[string]string{
				"com.docker.compose.project": "blog",
				"com.docker.compose.service": "web",
			},
			NetworkSettings: &container.NetworkSettingsSummary{
				Networks: map[string]*network.EndpointSettings{
					netName: {NetworkID: "net-9"}, // missing alias triggers ContainerInspect -> 404
				},
			},
		},
		{
			ID: "live-container",
			Labels: map[string]string{
				"com.docker.compose.project": "blog",
				"com.docker.compose.service": "web",
			},
			NetworkSettings: &container.NetworkSettingsSummary{
				Networks: map[string]*network.EndpointSettings{
					netName: {NetworkID: "net-9", Aliases: []string{svcAlias}},
				},
			},
		},
		{
			ID: "only-worker-gone",
			Labels: map[string]string{
				"com.docker.compose.project": "blog",
				"com.docker.compose.service": "worker",
			},
			NetworkSettings: &container.NetworkSettingsSummary{
				Networks: map[string]*network.EndpointSettings{
					netName: {NetworkID: "net-9"}, // missing alias triggers ContainerInspect -> 404
				},
			},
		},
	}
	md.inspectNotFound["gone-container"] = true
	md.inspectNotFound["only-worker-gone"] = true
	_, cli := md.server(t)

	e := engine{Client: cli, Context: t.Context(), ds: ds, ep: ep}
	sources, err := e.sources()
	require.NoError(t, err)
	require.Len(t, sources, 1, "service with 0 remaining replicas should be omitted")
	require.Equal(t, "9/900/web", sources[0].ID)
	require.Equal(t, 1, sources[0].Replicas)
	require.True(t, sources[0].Ready)
}
