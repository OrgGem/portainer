package docker_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func TestQuarantineRecreateStopsBeforeMutation(t *testing.T) {
	for _, name := range []string{"app", "portainer-vector"} {
		t.Run(name, func(t *testing.T) {
			daemon := t.Name()
			runtimepolicy.SetQuarantines(daemon, []runtimepolicy.Quarantine{{ID: "full-id", Name: name}})
			t.Cleanup(func() { runtimepolicy.SetQuarantines(daemon, nil) })
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.URL.Path == "/_ping":
					w.Header().Set("Api-Version", "1.51")
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/info"):
					_ = json.NewEncoder(w).Encode(system.Info{ID: daemon, OSType: "linux"})
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/"+name+"/json"):
					_ = json.NewEncoder(w).Encode(container.InspectResponse{
						ContainerJSONBase: &container.ContainerJSONBase{ID: "full-id", Name: "/" + name, State: &container.State{Status: container.StateExited}, HostConfig: &container.HostConfig{}},
						Config:            &container.Config{Image: "alpine:3.20"},
						NetworkSettings:   &container.NetworkSettings{},
					})
				default:
					t.Errorf("unexpected Docker action %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(server.URL, "http://")}
			svc := docker.NewContainerService(client.NewClientFactory(nil, nil), nil)
			for _, pull := range []bool{false, true} {
				_, err := svc.Recreate(t.Context(), ep, name, pull, "", "")
				require.ErrorIs(t, err, runtimepolicy.ErrQuarantined)
			}
		})
	}
}
