package deployments

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/fips"
	sigtest "github.com/portainer/portainer/pkg/testhelpers"
	"github.com/stretchr/testify/require"
)

func TestQuarantineRemoteComposeUnpacker(t *testing.T) {
	fips.InitFIPS(false)
	daemon := t.Name()
	runtimepolicy.SetQuarantines(daemon, []runtimepolicy.Quarantine{{ID: "id", Stack: "billing", Service: "api"}})
	t.Cleanup(func() { runtimepolicy.SetQuarantines(daemon, nil) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("Api-Version", "1.51")
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/info"):
			_ = json.NewEncoder(w).Encode(system.Info{ID: daemon, OSType: "linux", Swarm: swarm.Info{LocalNodeState: swarm.LocalNodeStateInactive}})
		default:
			t.Errorf("unexpected Docker action %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	ep := &portainer.Endpoint{Type: portainer.AgentOnDockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
	d := NewStackDeployer(nil, nil, nil, client.NewClientFactory(sigtest.NewSignatureService(t), nil), nil)
	for _, op := range []StackRemoteOperation{OperationDeploy, OperationComposeStart} {
		err := d.remoteStack(t.Context(), 1, &portainer.Stack{Name: "billing"}, ep, op, unpackerCmdBuilderOptions{})
		require.ErrorIs(t, err, runtimepolicy.ErrQuarantined)
	}
}
