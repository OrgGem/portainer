//go:build linux

package docker_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	sdk "github.com/docker/docker/client"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

// Use a disposable network-isolated fixture. In particular, confirm the
// Engine preserves the requested network ID on a created, not-yet-started ID.
func TestRecreateDockerNetworkHandoff(t *testing.T) {
	image := os.Getenv("PORTAINER_TEST_HYBRID_IMAGE")
	if image == "" {
		t.Skip("requires an isolated Docker host with an Alpine test image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	engine, err := sdk.NewClientWithOpts(sdk.FromEnv, sdk.WithAPIVersionNegotiation())
	require.NoError(t, err)
	defer engine.Close()
	require.True(t, strings.HasPrefix(engine.DaemonHost(), "unix://"))
	info, err := engine.Info(ctx)
	require.NoError(t, err)
	const key = "io.portainer.test.network-handoff"
	token := uuid.NewString()
	name := "handoff-" + token
	stop := 1
	cfg := &container.Config{Image: image, Cmd: []string{"sleep", "360"}, User: "65534:65534", StopTimeout: &stop, Labels: map[string]string{key: token, runtimepolicy.Label: "100000000:67108864:0"}}
	host := &container.HostConfig{NetworkMode: "none", ReadonlyRootfs: true, Resources: container.Resources{NanoCPUs: 100000000, Memory: 64 << 20}}
	old, err := engine.ContainerCreate(ctx, cfg, host, nil, nil, name)
	require.NoError(t, err)
	opts := container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", key+"="+token))}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		items, err := engine.ContainerList(cleanup, opts)
		require.NoError(t, err)
		for _, item := range items {
			require.Equal(t, token, item.Labels[key])
			require.NoError(t, engine.ContainerRemove(cleanup, item.ID, container.RemoveOptions{Force: true}))
		}
	}()
	require.NoError(t, engine.ContainerStart(ctx, old.ID, container.StartOptions{}))
	before, err := engine.ContainerInspect(ctx, old.ID)
	require.NoError(t, err)
	require.NotNil(t, before.NetworkSettings.Networks["none"])
	expected := before.NetworkSettings.Networks["none"].NetworkID
	require.NotEmpty(t, expected)
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "static"
	runtimepolicy.SetHostGate(info.ID, p, time.Now(), "normal", info.MemTotal*3/4>>20, nil, false)
	defer runtimepolicy.RemoveGate(info.ID)
	svc := docker.NewContainerService(client.NewClientFactory(nil, nil), nil)
	ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: engine.DaemonHost()}
	item, err := svc.Recreate(ctx, ep, old.ID, false, "", "")
	require.NoError(t, err)
	require.NotEqual(t, old.ID, item.ID)
	require.Equal(t, before.Name, item.Name)
	require.True(t, item.State.Running)
	require.NotNil(t, item.NetworkSettings.Networks["none"])
	require.Equal(t, expected, item.NetworkSettings.Networks["none"].NetworkID)
	items, err := engine.ContainerList(ctx, opts)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, item.ID, items[0].ID)
	t.Log("Verified a running replacement on the original network and no stale predecessor")
}
