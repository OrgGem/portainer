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

// A stopped or restarted service should never be disrupted because an
// inspection predating the image pull still describes a healthy process.
func TestRecreateRejectsDriftBeforeStop(t *testing.T) {
	for _, change := range []string{"auto-remove", "restart", "exited", "crash loop", "renamed", "wrong ID", "network ID", "network added", "CPU", "RAM", "storage", "failed read"} {
		t.Run(change, func(t *testing.T) {
			inspections, mutations := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/_ping" {
					w.Header().Set("Api-Version", "1.51")
					return
				}
				if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/containers/old/json") {
					mutations++
					http.Error(w, "unexpected Docker action", 409)
					return
				}
				inspections++
				old := container.InspectResponse{
					ContainerJSONBase: &container.ContainerJSONBase{
						ID: "old", Name: "/db",
						State:      &container.State{Running: true, StartedAt: "2026-01-01T01:00:00Z"},
						HostConfig: &container.HostConfig{Resources: container.Resources{NanoCPUs: 1e9, Memory: 512 << 20}},
					},
					Config:          &container.Config{Image: "alpine:3.20"},
					NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{"data": {NetworkID: "one"}}},
				}
				if change == "crash loop" {
					old.State.Restarting = true
				}
				old.HostConfig.AutoRemove = change == "auto-remove"
				if inspections > 1 {
					switch change {
					case "restart":
						old.State.StartedAt = "2026-01-01T01:01:00Z"
					case "exited":
						old.State.Running = false
					case "renamed":
						old.Name = "/other"
					case "wrong ID":
						old.ID = "other"
					case "network ID":
						old.NetworkSettings.Networks["data"].NetworkID = "two"
					case "network added":
						old.NetworkSettings.Networks["extra"] = &network.EndpointSettings{NetworkID: "additional"}
					case "CPU":
						old.HostConfig.NanoCPUs *= 2
					case "RAM":
						old.HostConfig.Memory *= 2
					case "storage":
						old.HostConfig.StorageOpt = map[string]string{"size": "10G"}
					case "failed read":
						w.WriteHeader(503)
						_ = json.NewEncoder(w).Encode(map[string]string{"message": "offline"})
						return
					}
				}
				_ = json.NewEncoder(w).Encode(old)
			}))
			svc := docker.NewContainerService(client.NewClientFactory(nil, nil), nil)
			ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(server.URL, "http://")}
			_, err := svc.Recreate(t.Context(), ep, "old", false, "", "")
			server.Close()
			require.ErrorContains(t, err, "before Stop")
			require.NotContains(t, err.Error(), "recovery pending")
			if change == "auto-remove" {
				require.Equal(t, 1, inspections)
			} else {
				require.Equal(t, 2, inspections)
			}
			require.Zero(t, mutations)
		})
	}
}
