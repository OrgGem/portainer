package docker_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/stretchr/testify/require"
)

// Exercise rollback independently of any resource limits. In particular,
// a failed request may be applied to Docker before the proxy loses the reply.
func TestRecreateRestoresUnmanagedContainer(t *testing.T) {
	for _, tc := range []struct {
		step               string
		starts, reconnects int
		remove, pending    bool
	}{
		{"delayed stop", 1, 0, false, false},
		{"bridge operational data cleared", 1, 1, false, false},
		{"restart just as Stop succeeds", 1, 1, false, false},
		{"Stop explicitly rejected", 0, 0, false, false},
		{"late created ID", 1, 1, true, false},
		{"late foreign ID", 0, 0, false, true},
		{"late running ID", 0, 0, false, true},
		{"lost first inspection", 1, 0, false, false},
		{"independent restart", 0, 0, false, true},
		{"stop unknown", 0, 0, false, true},
		{"lost reconnect reply", 1, 1, false, false},
		{"transient reconnect failure", 1, 2, false, false},
		{"one unreachable network", 0, 2, false, true},
		{"wrong network ID", 0, 1, false, true},
		{"new generation during reconnect", 0, 1, false, true},
		{"restarting during reconnect", 0, 1, false, true},
		{"network lost after Start", 1, 1, false, true},
		{"transient rename failure", 1, 1, false, false},
		{"lost create reply", 1, 1, true, false},
		{"other name owner", 0, 0, false, true},
		{"running replacement", 0, 0, false, true},
		{"name owner changed after lookup", 0, 0, false, true},
	} {
		t.Run(tc.step, func(t *testing.T) {
			const key = "io.portainer.recreate.id"
			name := "/db"
			running, stopRequested, created, removed := true, false, false, false
			starts, connects, restores, stopReads := 0, 0, 0, 0
			started := "2026-01-01T00:00:00Z"
			marker := ""
			attached := map[string]*network.EndpointSettings{"back": {NetworkID: "back"}, "monitor": {NetworkID: "monitor"}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fail := func(status int) {
					w.WriteHeader(status)
					_ = json.NewEncoder(w).Encode(map[string]string{"message": "simulated error"})
				}
				inspect := func(id, name, op string, state *container.State) {
					h := &container.HostConfig{}
					if tc.step == "bridge operational data cleared" {
						h.NetworkMode = "bridge"
						h.Links = []string{"/one:/db/one", "/two:/db/two"}
						if !stopRequested {
							attached["back"].EndpointID = "live"
							attached["back"].IPAddress = "172.17.0.2"
						} else {
							h.Links[0], h.Links[1] = h.Links[1], h.Links[0]
							if e := attached["back"]; e != nil {
								e.EndpointID, e.IPAddress = "", ""
							}
						}
					}
					_ = json.NewEncoder(w).Encode(container.InspectResponse{
						ContainerJSONBase: &container.ContainerJSONBase{ID: id, Name: name, State: state, HostConfig: h},
						Config:            &container.Config{Image: "alpine:3.20", Labels: map[string]string{key: op}},
						NetworkSettings:   &container.NetworkSettings{Networks: attached},
					})
				}
				switch path := strings.TrimPrefix(r.URL.Path, "/v1.51"); path {
				case "/_ping":
					w.Header().Set("Api-Version", "1.51")
					return
				case "/containers/old/json":
					if stopRequested {
						stopReads++
						switch tc.step {
						case "delayed stop":
							if stopReads == 2 {
								running = false
							}
						case "independent restart":
							started = "2026-01-01T00:01:00Z"
						case "lost first inspection":
							if stopReads == 1 {
								fail(503)
								return
							}
							if stopReads == 2 {
								running = false
							}
						case "stop unknown":
							fail(503)
							return
						}
					}
					state := &container.State{Running: running, StartedAt: started}
					if tc.step == "restarting during reconnect" && connects > 0 {
						state.Status = container.StateRestarting
					}
					inspect("old", name, "prior-operation", state)
					return
				case "/containers/old/stop":
					stopRequested = true
					switch tc.step {
					case "restart just as Stop succeeds":
						started = "2026-01-01T00:01:00Z"
					case "Stop explicitly rejected":
						// Simulate a manual stop right after Docker's refusal. No
						// caller-owned Stop, so no automatic restart is allowed.
						running = false
						fail(409)
						return
					}
					if tc.step == "delayed stop" || tc.step == "lost first inspection" || tc.step == "independent restart" || tc.step == "stop unknown" {
						fail(504)
						return
					}
					running = false
				case "/containers/old/rename":
					if name == "/db-old" {
						restores++
						if strings.HasPrefix(tc.step, "late ") && !removed {
							fail(409)
							return
						}
						if tc.step == "transient rename failure" && restores == 1 {
							fail(500)
							return
						}
						if created && !removed {
							t.Error("renaming over an existing container")
							fail(409)
							return
						}
					}
					name = r.URL.Query().Get("name")
				case "/networks/back/disconnect", "/networks/monitor/disconnect":
					delete(attached, strings.Split(path, "/")[2])
				case "/networks/back/connect":
					connects++
					if tc.step == "one unreachable network" || tc.step == "transient reconnect failure" && connects == 1 {
						fail(500)
						return
					}
					attached["back"] = &network.EndpointSettings{NetworkID: "back"}
					if tc.step == "wrong network ID" {
						attached["back"].NetworkID = "other"
					}
					if tc.step == "new generation during reconnect" {
						started = "2026-01-01T00:02:00Z"
					}
					if tc.step == "lost reconnect reply" {
						fail(504)
						return
					}
				case "/networks/monitor/connect":
					attached["monitor"] = &network.EndpointSettings{NetworkID: "monitor"}
				case "/containers/create":
					var cfg container.Config
					if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
						t.Error(err)
					}
					marker = cfg.Labels[key]
					if marker == "" || marker == "prior-operation" {
						t.Error("missing fresh replacement marker")
					}
					switch tc.step {
					case "lost create reply", "other name owner", "running replacement", "name owner changed after lookup", "late created ID", "late foreign ID", "late running ID":
						created = true
						fail(504)
					default:
						fail(500)
					}
					return
				case "/containers/db/json", "/containers/new/json":
					// A delayed Create can hold the name without yet exposing
					// the container to Inspect when the first Rename conflicts.
					if !created || removed || strings.HasPrefix(tc.step, "late ") && restores == 0 {
						fail(404)
						return
					}
					op := marker
					if tc.step == "other name owner" || tc.step == "late foreign ID" || tc.step == "name owner changed after lookup" && path == "/containers/new/json" {
						op = "unrelated"
					}
					inspect("new", "/db", op, &container.State{Running: tc.step == "running replacement" || tc.step == "late running ID", Status: "created"})
					return
				case "/containers/new":
					if !tc.remove || r.Method != http.MethodDelete || r.URL.Query().Get("force") == "1" {
						t.Error("unexpected removal")
					}
					removed = true
				case "/containers/old/start":
					if !stopRequested || running || name != "/db" || created && !removed || attached["monitor"] == nil || attached["back"] == nil || attached["back"].NetworkID != "back" {
						t.Error("unsafe restart")
					}
					starts++
					running = true
					if tc.step == "network lost after Start" {
						delete(attached, "back")
					}
				default:
					t.Errorf("unexpected %s %s", r.Method, path)
					fail(500)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			svc := docker.NewContainerService(client.NewClientFactory(nil, nil), nil)
			ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
			_, err := svc.Recreate(t.Context(), ep, "old", false, "", "")
			srv.Close()
			require.Error(t, err)
			require.Equal(t, tc.pending, strings.Contains(err.Error(), "recovery pending"), err.Error())
			require.Equal(t, tc.remove, removed)
			if tc.step == "late created ID" {
				require.Equal(t, 2, restores)
			}
			if tc.step == "late foreign ID" || tc.step == "late running ID" {
				require.Equal(t, 1, restores)
			}
			if tc.step == "Stop explicitly rejected" {
				require.Zero(t, stopReads)
			}
			require.Equal(t, tc.starts, starts)
			require.Equal(t, tc.reconnects, connects)
			if starts > 0 {
				require.True(t, running)
				require.NotNil(t, attached["monitor"])
				require.Equal(t, tc.step != "network lost after Start", attached["back"] != nil)
			}
		})
	}
}
