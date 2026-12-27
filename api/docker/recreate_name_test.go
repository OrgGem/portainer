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
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/stretchr/testify/require"
)

// After a lost Create response Docker can hold the name for a few seconds
// before the container shows up. The original must still come back.
func TestRecreateWaitsForReservedName(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		reservation, requestDelay, responseDelay time.Duration
		lateCreate                               bool
	}{
		{"fast Docker", 3 * time.Second, 0, 0, false},
		{"slow Docker", 5900 * time.Millisecond, 390 * time.Millisecond, 0, false},
		{"slow confirmation", 5900 * time.Millisecond, 830 * time.Millisecond, 0, false},
		{"late created ID", 5900 * time.Millisecond, 280 * time.Millisecond, 0, true},
		{"late created ID over slow Docker", 5900 * time.Millisecond, 610 * time.Millisecond, 0, true},
		{"late created ID via Agent", 5900 * time.Millisecond, 305 * time.Millisecond, 305 * time.Millisecond, true},
		{"late created ID with slow replies", 5900 * time.Millisecond, 0, 610 * time.Millisecond, true},
		{"late created ID with delayed replies", 5900 * time.Millisecond, 0, 560 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			verifyReservedNameRecovery(t, tc.reservation, tc.requestDelay, tc.responseDelay, tc.lateCreate)
		})
	}
}

func verifyReservedNameRecovery(t *testing.T, reservation, requestDelay, responseDelay time.Duration, lateCreate bool) {
	t.Helper()
	var mu sync.Mutex
	name, running, starts, restores := "/db", true, 0, 0
	var reservedUntil, firstRename time.Time
	var labels map[string]string
	removed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fail := func(status int) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Docker operation failed"})
		}
		// The daemon decides whether the name is visible when processing
		// the lookup. A slow reply cannot turn an earlier 404 into a hit.
		when := time.Now()
		if !reservedUntil.IsZero() {
			time.Sleep(requestDelay)
			defer time.Sleep(responseDelay)
		}
		switch path := strings.TrimPrefix(r.URL.Path, "/v1.51"); path {
		case "/_ping":
			w.Header().Set("Api-Version", "1.51")
			return
		case "/containers/old/json":
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: "old", Name: name, State: &container.State{Running: running}, HostConfig: &container.HostConfig{}},
				Config:            &container.Config{Image: "alpine:3.20"}, NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{}},
			})
			return
		case "/containers/db/json", "/containers/new/json":
			if lateCreate && !removed && time.Now().After(reservedUntil) {
				_ = json.NewEncoder(w).Encode(container.InspectResponse{
					ContainerJSONBase: &container.ContainerJSONBase{ID: "new", Name: "/db", State: &container.State{Status: "created"}},
					Config:            &container.Config{Labels: labels},
				})
				return
			}
			fail(404)
			return
		case "/containers/old/stop":
			running = false
		case "/containers/old/rename":
			to := "/" + strings.TrimPrefix(r.URL.Query().Get("name"), "/")
			if to == "/db" {
				restores++
				if firstRename.IsZero() {
					firstRename = when
				}
				if when.Sub(firstRename) >= 8*time.Second {
					t.Error("Rename issued after the repair window")
				}
				if time.Now().Before(reservedUntil) || lateCreate && !removed {
					fail(409)
					return
				}
			}
			name = to
		case "/containers/new":
			if r.Method != http.MethodDelete || r.URL.Query().Get("force") == "1" || !lateCreate || removed {
				t.Error("unsafe cleanup")
				fail(409)
				return
			}
			removed = true
		case "/containers/create":
			var cfg container.Config
			if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil || cfg.Labels["io.portainer.recreate.id"] == "" {
				t.Error("missing operation marker")
			}
			labels = cfg.Labels
			reservedUntil = time.Now().Add(reservation)
			fail(504)
			return
		case "/containers/old/start":
			if running || name != "/db" || lateCreate && !removed {
				t.Error("unsafe restart")
			}
			starts++
			running = true
		default:
			fail(404)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	svc := docker.NewContainerService(client.NewClientFactory(nil, nil), nil)
	ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
	_, err := svc.Recreate(t.Context(), ep, "old", false, "", "")

	srv.Close()
	t.Logf("rename attempts=%d starts=%d running=%t name=%s", restores, starts, running, name)
	require.LessOrEqual(t, restores, 5)
	require.Equal(t, lateCreate, removed)
	require.ErrorContains(t, err, "create container error")
	require.NotContains(t, err.Error(), "recovery pending")
	require.Equal(t, 1, starts)
	require.True(t, running)
	require.Equal(t, "/db", name)
}
