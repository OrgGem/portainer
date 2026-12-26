package docker_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimePolicyRecreate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		full      bool
		pressure  string
		wantError string
	}{
		{name: "credits existing container"},
		{name: "checks capacity before stop", full: true, wantError: "CPU budget"},
		{name: "uses verified pre-throttle allocation", pressure: "normal"},
		{name: "defers unsafe CPU recovery before stop", pressure: "high", wantError: "healthy and within budget"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, store := datastore.MustNewTestStore(t, true, false)
			p := portainer.DefaultRuntimeResourcePolicy()
			p.Enabled = true
			p.HostCPUPercent = p.CPUPercent
			require.NoError(t, store.Settings().UpdateSettings(&portainer.Settings{RuntimeResourcePolicy: &p}))
			labels := map[string]string{runtimepolicy.Label: "200000000:167772160:0"}
			var mu sync.Mutex
			var payload createdReplacement
			started := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/_ping" {
					w.Header().Set("Api-Version", "1.51")
					return
				}
				path := strings.TrimPrefix(r.URL.Path, "/v1.51")
				if tc.wantError != "" {
					assert.Equal(t, http.MethodGet, r.Method, "a rejected recreate should not stop or change the old container")
				}
				switch path {
				case "/containers/new/json":
					_ = json.NewEncoder(w).Encode(payload.inspect("/app", started))
				case "/containers/old/json":
					item := container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "old", Name: "/app", State: &container.State{}, HostConfig: &container.HostConfig{}}, Config: &container.Config{Image: "alpine:3.20", Labels: labels}, NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{}}}
					if tc.pressure != "" {
						item.HostConfig.NanoCPUs = 50000000
						item.HostConfig.MemoryReservation = 80 << 20
					}
					_ = json.NewEncoder(w).Encode(item)
				case "/info":
					_ = json.NewEncoder(w).Encode(system.Info{ID: t.Name(), NCPU: 1, MemTotal: 1600 << 20, OSType: "linux", CPUCfsQuota: true, CPUCfsPeriod: true, MemoryLimit: true})
				case "/containers/json":
					items := []container.Summary{{ID: "old", Labels: labels}}
					if tc.full {
						items = append(items, container.Summary{ID: "other", Labels: labels})
					}
					_ = json.NewEncoder(w).Encode(items)
				case "/containers/new/start":
					started = true
					w.WriteHeader(http.StatusNoContent)
				case "/containers/old/stop", "/containers/old/rename", "/containers/old":
					w.WriteHeader(http.StatusNoContent)
				case "/containers/create":
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
					assert.Equal(t, int64(200000000), payload.HostConfig.NanoCPUs)
					assert.Equal(t, int64(160<<20), payload.HostConfig.Memory)
					if tc.pressure != "" {
						assert.Equal(t, int64(80<<20), payload.HostConfig.MemoryReservation)
					}
					assert.NotEmpty(t, payload.Labels["io.portainer.recreate.id"])
					otherLabels := maps.Clone(payload.Labels)
					delete(otherLabels, "io.portainer.recreate.id")
					assert.Equal(t, labels, otherLabels)
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(container.CreateResponse{ID: "new"})
				default:
					t.Errorf("unexpected Docker request %s %s", r.Method, path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			svc := docker.NewContainerService(client.NewClientFactory(nil, nil), store)
			if tc.pressure != "" {
				a := runtimepolicy.DefaultAdaptivePolicy()
				a.Mode = "hybrid"
				runtimepolicy.SetGate(t.Name(), a, time.Now(), tc.pressure, 1400)
				runtimepolicy.RememberManagedHost(t.Name())
				t.Cleanup(func() { runtimepolicy.RemoveGate(t.Name()) })
				svc.CPURecovery = &recreateBaseline{t}
			}
			ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
			item, err := svc.Recreate(t.Context(), ep, "old", false, "", "")
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "new", item.ID)
		})
	}
}

type recreateBaseline struct{ t *testing.T }

func (c *recreateBaseline) RecreateCPU(daemon, id string, h *container.HostConfig) (int64, error) {
	require.Equal(c.t, c.t.Name(), daemon)
	require.Equal(c.t, "old", id)
	require.EqualValues(c.t, 50000000, h.NanoCPUs)
	return 200000000, nil
}

func (c *recreateBaseline) CarryRecreateCPU(daemon, oldID, newID string, current *container.HostConfig, ceiling int64) error {
	c.t.Fatal("unexpected deferred recovery")
	return nil
}

func TestRecreateRestoresPredecessorOnEarlyFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		running bool
		rename  bool
	}{
		{"rename", true, true}, {"network", true, false}, {"previously stopped", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, store := datastore.MustNewTestStore(t, true, false)
			var renamed, restarted, disconnected, reconnected int
			name := "/app"
			running := tc.running
			connections := map[string]*network.EndpointSettings{"a": {NetworkID: "a"}, "b": {NetworkID: "b"}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch path := strings.TrimPrefix(r.URL.Path, "/v1.51"); path {
				case "/_ping":
					w.Header().Set("Api-Version", "1.51")
					return
				case "/containers/app/json", "/containers/original/json":
					_ = json.NewEncoder(w).Encode(container.InspectResponse{
						ContainerJSONBase: &container.ContainerJSONBase{ID: "original", Name: name, HostConfig: &container.HostConfig{}, State: &container.State{Running: running}},
						Config:            &container.Config{Image: "alpine:3.20"},
						NetworkSettings:   &container.NetworkSettings{Networks: connections},
					})
					return
				case "/info":
					_ = json.NewEncoder(w).Encode(system.Info{ID: t.Name(), OSType: "linux"})
					return
				case "/containers/original/stop":
					running = false
				case "/containers/original/rename":
					renamed++
					if tc.rename {
						http.Error(w, "rename failed", 500)
						return
					}
					name = r.URL.Query().Get("name")
				case "/networks/a/disconnect", "/networks/b/disconnect":
					disconnected++
					if disconnected == 2 {
						http.Error(w, "network failed", 500)
						return
					}
					delete(connections, strings.Split(path, "/")[2])
				case "/networks/a/connect", "/networks/b/connect":
					reconnected++
					key := strings.Split(path, "/")[2]
					connections[key] = &network.EndpointSettings{NetworkID: key}
				case "/containers/original/start":
					restarted++
					running = true
				default:
					t.Errorf("unexpected Docker request %s", path)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			svc := docker.NewContainerService(client.NewClientFactory(nil, nil), store)
			ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
			_, err := svc.Recreate(t.Context(), ep, "app", false, "", "")
			srv.Close()
			require.Error(t, err)
			require.NotContains(t, err.Error(), "recovery pending")
			if tc.rename {
				require.Equal(t, 1, renamed)
				require.Zero(t, reconnected)
			} else {
				require.Equal(t, 2, renamed)
				require.Equal(t, 1, reconnected)
			}
			require.Equal(t, tc.running, restarted == 1)
		})
	}
}
