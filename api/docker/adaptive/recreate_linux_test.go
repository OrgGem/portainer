//go:build linux

package adaptive

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

// Exercise the real Stop, Rename and rollback sequence on an isolated daemon.
// A unique local-only tag makes Create fail without pulling anything. The
// adoption and host sample exist only in this test process.
func TestHybridDockerRollback(t *testing.T) {
	image := os.Getenv("PORTAINER_TEST_HYBRID_IMAGE")
	if image == "" {
		t.Skip("set PORTAINER_TEST_HYBRID_IMAGE on an isolated Docker host")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	require.NoError(t, err)
	defer cli.Close()
	require.True(t, strings.HasPrefix(cli.DaemonHost(), "unix://"), "rollback test requires a local Unix socket")
	info, err := cli.Info(ctx)
	require.NoError(t, err)
	if reason := unsupported(info); reason != "" {
		if os.Getenv("CI") == "true" {
			t.Fatal(reason)
		}
		t.Skip(reason)
	}

	const (
		cpu    = 100_000_000
		ram    = 64 << 20
		marker = "io.portainer.test.rollback"
	)
	token := uuid.NewString()
	name := "rollback-" + token
	stopTimeout := 1
	cfg := &container.Config{
		Image: image, Cmd: []string{"sleep", "360"}, User: "65534:65534",
		Labels: map[string]string{marker: token}, StopTimeout: &stopTimeout,
	}
	host := &container.HostConfig{
		NetworkMode: "none", ReadonlyRootfs: true,
		Resources: container.Resources{NanoCPUs: cpu, Memory: ram},
	}
	tmp, err := cli.ContainerCreate(ctx, cfg, host, nil, nil, name)
	require.NoError(t, err)
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		require.NoError(t, cli.ContainerRemove(cleanup, tmp.ID, container.RemoveOptions{Force: true}))
	}()
	require.NoError(t, cli.ContainerStart(ctx, tmp.ID, container.StartOptions{}))
	before, err := cli.ContainerInspect(ctx, tmp.ID)
	require.NoError(t, err)
	require.True(t, before.State.Running)
	require.NotNil(t, before.NetworkSettings.Networks["none"])

	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	p.Rules = []runtimepolicy.Rule{{Scope: "container", Target: name, Priority: "normal", Adopt: true}}
	held := runtimepolicy.Adopted{CPU: cpu, Memory: ram, MaxCPU: cpu, MaxMemory: ram}
	at := time.Now()
	runtimepolicy.SetHostGate(info.ID, p, at, "normal", info.MemTotal*3/4>>20, map[string]runtimepolicy.Adopted{tmp.ID: held}, false)
	defer runtimepolicy.RemoveGate(info.ID)

	ep := &portainer.Endpoint{Type: portainer.DockerEnvironment, URL: cli.DaemonHost()}
	svc := docker.NewContainerService(dockerclient.NewClientFactory(nil, nil), nil)
	missingTag := "missing-" + token
	_, err = svc.Recreate(ctx, ep, tmp.ID, false, missingTag, "")
	require.ErrorContains(t, err, "create container error")
	require.ErrorContains(t, err, missingTag)
	require.NotContains(t, err.Error(), "recovery pending")

	after, err := cli.ContainerInspect(ctx, name)
	require.NoError(t, err)
	require.Equal(t, tmp.ID, after.ID)
	require.True(t, after.State.Running)
	require.NotEqual(t, before.State.StartedAt, after.State.StartedAt)
	require.EqualValues(t, cpu, after.HostConfig.NanoCPUs)
	require.EqualValues(t, ram, after.HostConfig.Memory)
	require.Equal(t, before.HostConfig.NetworkMode, after.HostConfig.NetworkMode)
	require.Len(t, after.NetworkSettings.Networks, 1)
	require.NotNil(t, after.NetworkSettings.Networks["none"])
	require.Equal(t, before.NetworkSettings.Networks["none"].NetworkID, after.NetworkSettings.Networks["none"].NetworkID)
	items, err := cli.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", marker+"="+token))})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, tmp.ID, items[0].ID)
	reservation, ok := runtimepolicy.AdoptedLimits(info.ID, tmp.ID)
	require.True(t, ok)
	require.EqualValues(t, cpu, reservation.CPU)
	reservedRAM := runtimepolicy.PendingMemory(info.ID, at)
	require.Positive(t, reservedRAM)
	t.Logf("Rollback restored original ID, name, CPU, RAM and network. One test container, %d bytes held during startup", reservedRAM)
}
