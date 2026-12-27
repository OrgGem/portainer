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
	type fault int
	const (
		delayedStop fault = iota
		clearedBridge
		restartOnStop
		rejectedStop
		lostCreate
		foreignID
		runningID
		lostInspection
		independentRestart
		unknownStop
		lostReconnect
		retryConnect
		failedConnect
		wrongNetwork
		newProcess
		restarting
		lostNetwork
		retryRename
		changedOwner
	)
	for _, tc := range []struct {
		name                         string
		fault                        fault
		late                         bool
		starts, reconnects, restores int
		remove, pending              bool
	}{
		{name: "delayed stop", fault: delayedStop, starts: 1},
		{name: "bridge operational data cleared", fault: clearedBridge, starts: 1, reconnects: 1},
		{name: "restart just as Stop succeeds", fault: restartOnStop, starts: 1, reconnects: 1},
		{name: "Stop explicitly rejected", fault: rejectedStop},
		{name: "late created ID", fault: lostCreate, late: true, starts: 1, reconnects: 1, restores: 2, remove: true},
		{name: "late foreign ID", fault: foreignID, late: true, restores: 1, pending: true},
		{name: "late running ID", fault: runningID, late: true, restores: 1, pending: true},
		{name: "lost first inspection", fault: lostInspection, starts: 1},
		{name: "independent restart", fault: independentRestart, pending: true},
		{name: "stop unknown", fault: unknownStop, pending: true},
		{name: "lost reconnect reply", fault: lostReconnect, starts: 1, reconnects: 1},
		{name: "transient reconnect failure", fault: retryConnect, starts: 1, reconnects: 2},
		{name: "one unreachable network", fault: failedConnect, reconnects: 2, pending: true},
		{name: "wrong network ID", fault: wrongNetwork, reconnects: 1, pending: true},
		{name: "new generation during reconnect", fault: newProcess, reconnects: 1, pending: true},
		{name: "restarting during reconnect", fault: restarting, reconnects: 1, pending: true},
		{name: "network lost after Start", fault: lostNetwork, starts: 1, reconnects: 1, pending: true},
		{name: "transient rename failure", fault: retryRename, starts: 1, reconnects: 1},
		{name: "lost create reply", fault: lostCreate, starts: 1, reconnects: 1, remove: true},
		{name: "other name owner", fault: foreignID, pending: true},
		{name: "running replacement", fault: runningID, pending: true},
		{name: "name owner changed after lookup", fault: changedOwner, pending: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
					if tc.fault == clearedBridge {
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
						switch tc.fault {
						case delayedStop:
							if stopReads == 2 {
								running = false
							}
						case independentRestart:
							started = "2026-01-01T00:01:00Z"
						case lostInspection:
							if stopReads == 1 {
								fail(503)
								return
							}
							if stopReads == 2 {
								running = false
							}
						case unknownStop:
							fail(503)
							return
						}
					}
					state := &container.State{Running: running, StartedAt: started}
					if tc.fault == restarting && connects > 0 {
						state.Status = container.StateRestarting
					}
					inspect("old", name, "prior-operation", state)
					return
				case "/containers/old/stop":
					stopRequested = true
					switch tc.fault {
					case restartOnStop:
						started = "2026-01-01T00:01:00Z"
					case rejectedStop:
						// Simulate a manual stop right after Docker's refusal. No
						// caller-owned Stop, so no automatic restart is allowed.
						running = false
						fail(409)
						return
					case delayedStop, lostInspection, independentRestart, unknownStop:
						fail(504)
						return
					}
					running = false
				case "/containers/old/rename":
					if name == "/db-old" {
						restores++
						if tc.late && !removed {
							fail(409)
							return
						}
						if tc.fault == retryRename && restores == 1 {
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
					if tc.fault == failedConnect || tc.fault == retryConnect && connects == 1 {
						fail(500)
						return
					}
					attached["back"] = &network.EndpointSettings{NetworkID: "back"}
					if tc.fault == wrongNetwork {
						attached["back"].NetworkID = "other"
					}
					if tc.fault == newProcess {
						started = "2026-01-01T00:02:00Z"
					}
					if tc.fault == lostReconnect {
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
					switch tc.fault {
					case lostCreate, foreignID, runningID, changedOwner:
						created = true
						fail(504)
					default:
						fail(500)
					}
					return
				case "/containers/db/json", "/containers/new/json":
					// A delayed Create can hold the name without yet exposing
					// the container to Inspect when the first Rename conflicts.
					if !created || removed || tc.late && restores == 0 {
						fail(404)
						return
					}
					op := marker
					if tc.fault == foreignID || tc.fault == changedOwner && path == "/containers/new/json" {
						op = "unrelated"
					}
					inspect("new", "/db", op, &container.State{Running: tc.fault == runningID, Status: "created"})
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
					if tc.fault == lostNetwork {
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
			if tc.restores != 0 {
				require.Equal(t, tc.restores, restores)
			}
			if tc.fault == rejectedStop {
				require.Zero(t, stopReads)
			}
			require.Equal(t, tc.starts, starts)
			require.Equal(t, tc.reconnects, connects)
			if starts > 0 {
				require.True(t, running)
				require.NotNil(t, attached["monitor"])
				require.Equal(t, tc.fault != lostNetwork, attached["back"] != nil)
			}
		})
	}
}
