package runtimeoptions

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/stretchr/testify/require"
)

type resources struct{}

func (resources) VolumeInspect(context.Context, string) (volume.Volume, error) {
	return volume.Volume{Name: "cache"}, nil
}
func (resources) NetworkInspect(context.Context, string, network.InspectOptions) (network.Inspect, error) {
	return network.Inspect{Name: "app-net", ID: "net-id", Driver: "bridge", Scope: "local"}, nil
}

func TestResolveAndApply(t *testing.T) {
	input := Options{
		Network: "app-net",
		Mounts:  []Mount{{Type: "bind", Source: "/srv/config", Target: "/mnt/reference", ReadOnly: true}, {Type: "volume", Source: "cache", Target: "/mnt/cache"}},
		Env:     []Variable{{Name: "TZ", Value: "Asia/Ho_Chi_Minh"}, {Name: "APP_STAGE", Value: "example=1"}},
	}
	runtime, err := Resolve(t.Context(), resources{}, &input, nil)
	require.NoError(t, err)
	require.Equal(t, "net-id", runtime.NetworkID)
	visible := runtime.Public()
	encoded, err := json.Marshal(visible)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "example=1")
	require.True(t, visible.Env[0].Keep)
	restored, err := Resolve(t.Context(), resources{}, visible, runtime)
	require.NoError(t, err)
	require.Equal(t, runtime, restored)
	require.Equal(t, "example=1", restored.Env[1].Value)
	cfg := &container.Config{Env: []string{"TZ=UTC", "VECTOR_LOG=warn"}}
	hc := &container.HostConfig{}
	restored.Apply(cfg, hc)
	require.ElementsMatch(t, []string{"TZ=Asia/Ho_Chi_Minh", "APP_STAGE=example=1", "VECTOR_LOG=warn"}, cfg.Env)
	require.Equal(t, container.NetworkMode("net-id"), hc.NetworkMode)
	require.True(t, hc.Mounts[0].ReadOnly)
	require.True(t, hc.Mounts[1].VolumeOptions.NoCopy)
	v := container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{HostConfig: hc, State: &container.State{Running: true}}, Config: cfg,
		NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{"app-net": {NetworkID: "net-id"}}},
		Mounts:          []container.MountPoint{{Type: "bind", Source: "/srv/config", Destination: "/mnt/reference"}, {Type: "volume", Name: "cache", Destination: "/mnt/cache", RW: true}}}
	require.True(t, runtime.Matches(v))
	v.Mounts[0].RW = true
	require.False(t, runtime.Matches(v))
	v.Mounts[0].RW = false
	v.NetworkSettings.Networks["app-net"].NetworkID = "different"
	require.False(t, runtime.Matches(v))
	defaults, err := Resolve(t.Context(), resources{}, nil, runtime)
	require.NoError(t, err)
	require.Equal(t, runtime, defaults)
	cleared, err := Resolve(t.Context(), resources{}, &Options{}, runtime)
	require.NoError(t, err)
	require.Equal(t, &Options{}, cleared)
}

func TestInvalidSettings(t *testing.T) {
	for _, target := range []string{"/config", "/conf/extra", "/ctl", "/bridge", "/tmp", "/var/lib", "/var/lib/vector/data", "/exports", "/run", "/var/run/docker.sock", "/", "not-absolute", "/opt/../data"} {
		_, err := Resolve(t.Context(), resources{}, &Options{Mounts: []Mount{{Type: "volume", Source: "cache", Target: target}}}, nil)
		require.Error(t, err, target)
	}
	for _, input := range []Options{
		{Network: "host"}, {Network: "portainer-ingress-pt-old"}, {Network: "app-net", NetworkID: "old"},
		{Env: []Variable{{Name: "TZ", Keep: true}}}, {Env: []Variable{{Name: "TZ"}, {Name: "TZ"}}},
		{Env: []Variable{{Name: "LD_PRELOAD"}}}, {Env: []Variable{{Name: "A=B"}}},
		{Mounts: []Mount{{Type: "volume", Source: "missing", Target: "/opt/data"}}},
		{Mounts: []Mount{{Type: "bind", Source: "/var/run/docker.sock", Target: "/mnt/socket"}}},
		{Mounts: []Mount{{Type: "bind", Source: "/srv/log", Target: "/mnt/log"}, {Type: "volume", Source: "cache", Target: "/mnt"}}},
	} {
		_, err := Resolve(t.Context(), resources{}, &input, nil)
		require.Error(t, err)
	}
}

func TestRemovedRowsSurviveReceiptRoundTrip(t *testing.T) {
	for _, opts := range []Options{
		{Network: "app-net", Mounts: []Mount{}},
		{Network: "app-net", Env: []Variable{}},
		{Mounts: []Mount{}, Env: []Variable{}},
	} {
		resolved, err := Resolve(t.Context(), resources{}, &opts, nil)
		require.NoError(t, err)
		encoded, err := json.Marshal(resolved.Public())
		require.NoError(t, err)
		var receipt Options
		require.NoError(t, json.Unmarshal(encoded, &receipt))
		require.Equal(t, resolved.Public(), &receipt)
	}
}
