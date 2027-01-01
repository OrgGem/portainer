package deployments

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	portainer "github.com/portainer/portainer/api"
	dockerclient "github.com/portainer/portainer/api/docker/client"

	"github.com/stretchr/testify/require"
)

func checkoutTestEndpoint(t *testing.T, daemon string, containers func() string) *portainer.Endpoint {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("local Docker Unix socket")
	}
	sock := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", sock)
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", "1.45")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			fmt.Fprint(w, "OK")
		case strings.HasSuffix(r.URL.Path, "/info"):
			fmt.Fprintf(w, `{"ID":%q}`, daemon)
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			if r.URL.Query().Get("all") != "1" || r.URL.Query().Has("filters") {
				http.Error(w, "incomplete inventory requested", http.StatusBadRequest)
				return
			}
			if body := containers(); body != "" {
				fmt.Fprint(w, body)
			} else {
				http.Error(w, "inventory unavailable", http.StatusServiceUnavailable)
			}
		default:
			http.NotFound(w, r)
		}
	})}
	t.Cleanup(func() { _ = server.Close() })
	go func() { _ = server.Serve(listener) }()
	return &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "unix://" + sock}
}

func TestCheckoutInspector(t *testing.T) {
	var calls atomic.Int32
	ep := checkoutTestEndpoint(t, "host", func() string {
		if calls.Add(1) > 1 {
			return "[]"
		}
		return `[
			{"Id":"stopped","State":"exited","Mounts":[
				{"Type":"bind","Source":"/stacks/1/"},
				{"Type":"bind","Source":"/stacks/1/data/./db"},
				{"Type":"bind","Source":"/stacks/10/data"}]},
			{"Id":"orphan","State":"running","Mounts":[{"Type":"bind","Source":"/stacks/1/conf","RW":false}]},
			{"Id":"other","Mounts":[{"Type":"bind","Source":"/stacks"}]},
			{"Id":"volume","Mounts":[{"Type":"volume","Source":"/stacks/1/vol"}]}
		]`
	})
	ctx, cancel := context.WithCancel(t.Context())
	inspect := checkoutInspector(ctx, dockerclient.NewClientFactory(nil, nil), ep, "host")
	cancel()
	snapshot, err := inspect()
	require.NoError(t, err)
	require.Equal(t, "host", snapshot.Daemon)
	require.Equal(t, map[string][]string{
		"stopped": {"/stacks/1", "/stacks/1/data/db", "/stacks/10/data"},
		"orphan":  {"/stacks/1/conf"},
		"other":   {"/stacks"},
		"volume":  nil,
	}, snapshot.Mounts)
	require.Equal(t, map[string][]string{
		"stopped": {".", "data/db"},
		"orphan":  {"conf"},
	}, snapshot.owners("/stacks/1"))

	after, err := inspect()
	require.NoError(t, err)
	require.Empty(t, after.Mounts)
	require.Len(t, snapshot.Mounts, 4)
}

func TestCheckoutInspectorFailsClosed(t *testing.T) {
	for _, tc := range []struct{ name, daemon, host, containers string }{
		{"unknown", "", "", "[]"},
		{"changed", "other", "host", "[]"},
		{"unavailable", "host", "", ""},
		{"null", "host", "", "null"},
		{"missing ID", "host", "", `[{"Id":"a"},{}]`},
		{"duplicate", "host", "", `[{"Id":"a"},{"Id":"a"}]`},
		{"relative", "host", "", `[{"Id":"a","Mounts":[{"Type":"bind","Source":"data"}]}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ep := checkoutTestEndpoint(t, tc.daemon, func() string { return tc.containers })
			snapshot, err := checkoutInspector(t.Context(), dockerclient.NewClientFactory(nil, nil), ep, tc.host)()
			require.Error(t, err)
			require.Zero(t, snapshot)
		})
	}
}
