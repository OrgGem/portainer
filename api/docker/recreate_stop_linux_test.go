//go:build linux

package docker_test

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	sdk "github.com/docker/docker/client"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/stretchr/testify/require"
)

// Use an isolated Docker host. The proxy cancels the Stop call while
// Docker continues shutting down the disposable Alpine process.
func TestRecreateDockerDelayedStop(t *testing.T) {
	testRecreateEngine(t, false)
}

// The proxy delivers the first Inspect only after a real restart of the
// disposable container. Recreate must detect drift without sending Stop.
func TestRecreateDockerRestartBeforeStop(t *testing.T) {
	testRecreateEngine(t, true)
}

func testRecreateEngine(t *testing.T, restart bool) {
	t.Helper()
	image := os.Getenv("PORTAINER_TEST_HYBRID_IMAGE")
	if image == "" {
		t.Skip("requires an isolated Docker host with an Alpine test image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	engine, err := sdk.NewClientWithOpts(sdk.FromEnv, sdk.WithAPIVersionNegotiation())
	require.NoError(t, err)
	defer engine.Close()
	socket, local := strings.CutPrefix(engine.DaemonHost(), "unix://")
	require.True(t, local, "requires a local Docker socket")
	stop := 45
	cfg := &container.Config{
		Image: image, User: "65534:65534", StopTimeout: &stop,
		Cmd: []string{"sh", "-c", "trap 'sleep 16; exit 0' TERM; echo ready; while true; do sleep 1; done"},
	}
	if restart {
		cfg.Cmd = []string{"sh", "-c", "echo ready; exec sleep 480"}
		stop = 1
	}
	h := &container.HostConfig{NetworkMode: "none", ReadonlyRootfs: true, Resources: container.Resources{Memory: 64 << 20, NanoCPUs: 500000000}}
	old, err := engine.ContainerCreate(ctx, cfg, h, nil, nil, "stop-"+uuid.NewString())
	require.NoError(t, err)
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		require.NoError(t, engine.ContainerRemove(cleanup, old.ID, container.RemoveOptions{Force: true}))
	}()
	require.NoError(t, engine.ContainerStart(ctx, old.ID, container.StartOptions{}))
	// Wait for the process to install its slow shutdown handler.
	logs, err := engine.ContainerLogs(ctx, old.ID, container.LogsOptions{ShowStdout: true, Follow: true})
	require.NoError(t, err)
	defer logs.Close()
	_, err = bufio.NewReader(logs).ReadString('\n')
	require.NoError(t, err)
	before, err := engine.ContainerInspect(ctx, old.ID)
	require.NoError(t, err)
	require.True(t, before.State.Running)
	dst, err := url.Parse("http://docker")
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(dst)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	proxy.Transport = transport
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("unexpected proxy error %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = w.Write([]byte(`{"message":"Stop timed out at proxy"}`))
	}
	var injected, mutation atomic.Bool
	if restart {
		proxy.ModifyResponse = func(res *http.Response) error {
			if res.StatusCode == http.StatusOK && strings.HasSuffix(res.Request.URL.Path, "/containers/"+old.ID+"/json") && injected.CompareAndSwap(false, true) {
				return engine.ContainerRestart(ctx, old.ID, container.StopOptions{Timeout: &stop})
			}
			return nil
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if restart && r.Method != http.MethodGet && r.Method != http.MethodHead {
			mutation.Store(true)
			http.Error(w, "unexpected Recreate mutation", http.StatusConflict)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/stop") {
			short, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			r = r.WithContext(short)
		}
		proxy.ServeHTTP(w, r)
	}))
	defer srv.Close()
	svc := docker.NewContainerService(client.NewClientFactory(nil, nil), nil)
	ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}
	started := time.Now()
	_, err = svc.Recreate(ctx, ep, old.ID, false, "", "")
	if restart {
		require.True(t, injected.Load())
		require.False(t, mutation.Load())
		require.ErrorContains(t, err, "changed before Stop")
	} else {
		require.ErrorContains(t, err, "stop container error")
		require.ErrorContains(t, err, "Stop timed out at proxy")
	}
	require.NotContains(t, err.Error(), "recovery pending")
	after, err := engine.ContainerInspect(ctx, old.ID)
	require.NoError(t, err)
	require.True(t, after.State.Running)
	require.Equal(t, before.ID, after.ID)
	require.Equal(t, before.Name, after.Name)
	require.NotEqual(t, before.State.StartedAt, after.State.StartedAt)
	require.Equal(t, before.HostConfig.Resources, after.HostConfig.Resources)
	if restart {
		t.Log("Detected restart before Stop. Zero Recreate mutations, original name, ID and limits preserved")
		return
	}
	t.Logf("Confirmed delayed Stop and restored the original ID after %s", time.Since(started))
}
