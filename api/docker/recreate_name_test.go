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
	var mu sync.Mutex
	name, running, starts := "/db", true, 0
	var reservedUntil time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fail := func(status int) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Docker operation failed"})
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
		case "/containers/db/json":
			fail(404)
			return
		case "/containers/old/stop":
			running = false
		case "/containers/old/rename":
			to := "/" + strings.TrimPrefix(r.URL.Query().Get("name"), "/")
			if to == "/db" && time.Now().Before(reservedUntil) {
				fail(409)
				return
			}
			name = to
		case "/containers/create":
			reservedUntil = time.Now().Add(3 * time.Second)
			fail(504)
			return
		case "/containers/old/start":
			starts++
			running = true
		default:
			fail(404)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	svc := docker.NewContainerService(client.NewClientFactory(nil, nil), nil)
	ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
	_, err := svc.Recreate(t.Context(), ep, "old", false, "", "")

	require.ErrorContains(t, err, "create container error")
	require.NotContains(t, err.Error(), "recovery pending")
	require.Equal(t, 1, starts)
	require.True(t, running)
	require.Equal(t, "/db", name)
}
