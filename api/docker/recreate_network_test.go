package docker_test

import (
	"encoding/json"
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
	"github.com/stretchr/testify/require"
)

// Docker may acknowledge Connect even though another actor has already
// changed the attachment. Exercise both sides of Start and metadata handoff.
func TestRecreateNetworkHandoff(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		before, after, duringRemoval  bool
		wrongID, unmanaged, lostStart bool
	}{
		{name: "healthy"},
		{name: "missing before Start", before: true},
		{name: "wrong ID before Start", before: true, wrongID: true},
		{name: "missing after Start", after: true},
		{name: "wrong ID after Start", after: true, wrongID: true},
		{name: "lost Start response", after: true, lostStart: true},
		{name: "changed during cleanup", duringRemoval: true},
		{name: "unmanaged before Start", before: true, unmanaged: true},
		{name: "unmanaged after Start", after: true, unmanaged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, store := datastore.MustNewTestStore(t, true, false)
			hook := &portainer.Webhook{EndpointID: 1, ResourceID: "old", Token: "test"}
			require.NoError(t, store.Webhook().Create(hook))
			daemon := t.Name()
			if !tc.unmanaged {
				p := runtimepolicy.DefaultAdaptivePolicy()
				p.Mode = "hybrid"
				runtimepolicy.SetHostGate(daemon, p, time.Now(), "normal", 6000, nil, false)
				defer runtimepolicy.RemoveGate(daemon)
			}
			var mu sync.Mutex
			name := "/app"
			oldRunning, newRunning := true, false
			oldRemoved, newRemoved := false, false
			oldStarts, newStarts := 0, 0
			var created createdReplacement
			original := map[string]*network.EndpointSettings{"back": {NetworkID: "aaa"}, "monitor": {NetworkID: "bbb"}}
			replacement := map[string]*network.EndpointSettings{"back": {NetworkID: "aaa"}, "monitor": {NetworkID: "bbb"}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				reply := func(v any) {
					if err := json.NewEncoder(w).Encode(v); err != nil {
						t.Error(err)
					}
				}
				switch path := strings.TrimPrefix(r.URL.Path, "/v1.51"); path {
				case "/_ping":
					w.Header().Set("Api-Version", "1.51")
					return
				case "/info":
					reply(system.Info{ID: daemon, NCPU: 4, MemTotal: 8 << 30, OSType: "linux", CPUCfsQuota: true, CPUCfsPeriod: true, MemoryLimit: true})
					return
				case "/containers/json":
					reply([]container.Summary{{ID: "old", Names: []string{name}, State: "running", Labels: map[string]string{runtimepolicy.Label: "500000000:67108864:0"}}})
					return
				case "/containers/old/json":
					reply(container.InspectResponse{
						ContainerJSONBase: &container.ContainerJSONBase{ID: "old", Name: name, State: &container.State{Running: oldRunning}, HostConfig: &container.HostConfig{Resources: container.Resources{NanoCPUs: 500000000, Memory: 64 << 20}}},
						Config:            &container.Config{Image: "alpine:3.20", Labels: map[string]string{runtimepolicy.Label: "500000000:67108864:0"}},
						NetworkSettings:   &container.NetworkSettings{Networks: original},
					})
					return
				case "/containers/old/stop":
					oldRunning = false
				case "/containers/old/rename":
					name = r.URL.Query().Get("name")
				case "/networks/aaa/disconnect":
					delete(original, "back")
				case "/networks/bbb/disconnect":
					delete(original, "monitor")
				case "/networks/aaa/connect", "/networks/bbb/connect":
					var req struct{ Container string }
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					if req.Container == "old" {
						id := strings.Split(path, "/")[2]
						key := map[string]string{"aaa": "back", "bbb": "monitor"}[id]
						original[key] = &network.EndpointSettings{NetworkID: id}
					}
				case "/containers/create":
					if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
						t.Error(err)
					}
					w.WriteHeader(http.StatusCreated)
					reply(container.CreateResponse{ID: "new"})
					return
				case "/containers/new/json":
					if tc.before || tc.after && newRunning || tc.duringRemoval && oldRemoved {
						if tc.wrongID {
							replacement["monitor"] = &network.EndpointSettings{NetworkID: "different"}
						} else {
							delete(replacement, "monitor")
						}
					}
					item := created.inspect("/app", newRunning)
					item.NetworkSettings.Networks = replacement
					reply(item)
					return
				case "/containers/new/start":
					newStarts++
					newRunning = true
					if tc.lostStart {
						w.WriteHeader(http.StatusGatewayTimeout)
						reply(map[string]string{"message": "response lost"})
						return
					}
				case "/containers/new":
					newRemoved = true
				case "/containers/old":
					oldRemoved = true
				case "/containers/old/start":
					oldStarts++
					oldRunning = true
				default:
					t.Errorf("unexpected Docker call %s %s", r.Method, path)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			svc := docker.NewContainerService(client.NewClientFactory(nil, nil), store)
			ep := &portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
			_, err := svc.Recreate(t.Context(), ep, "old", false, "", "")
			srv.Close()
			current, readErr := store.Webhook().Read(hook.ID)
			require.NoError(t, readErr)
			switch {
			case tc.before:
				require.ErrorContains(t, err, "networks before Start")
				require.Zero(t, newStarts)
				require.True(t, newRemoved && oldRunning && !oldRemoved)
				require.Equal(t, 1, oldStarts)
				require.Equal(t, "/app", name)
				require.Equal(t, "old", current.ResourceID)
			case tc.after || tc.duringRemoval:
				require.ErrorContains(t, err, "recovery pending")
				require.Equal(t, tc.duringRemoval, oldRemoved)
				require.True(t, newRunning && !newRemoved && !oldRunning)
				require.Zero(t, oldStarts)
				require.Equal(t, "old", current.ResourceID)
				if tc.unmanaged {
					var queued []struct{ OriginalNetworks string }
					require.NoError(t, store.Connection().GetObject("settings", []byte("docker-recreate-links-v1"), &queued))
					require.Len(t, queued, 1)
					require.JSONEq(t, `{"back":"aaa","monitor":"bbb"}`, queued[0].OriginalNetworks)
				} else {
					recovery := runtimepolicy.RecoveryRecords(daemon)["old"]
					require.True(t, recovery.HandoffPending)
					require.Equal(t, "new", recovery.ReplacementID)
					require.JSONEq(t, `{"back":"aaa","monitor":"bbb"}`, recovery.OriginalNetworks)
				}
			default:
				require.NoError(t, err)
				require.True(t, oldRemoved && newRunning)
				require.Equal(t, "new", current.ResourceID)
			}
		})
	}
}
