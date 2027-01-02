package websocket

import (
	_ "embed"
	"strconv"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/google/uuid"
	"github.com/portainer/portainer/api/docker"
)

var (
	//go:embed browser/stock-session.sh
	stockSession string
	//go:embed browser/stock-bridge.sh
	stockBridge string
	//go:embed browser/policies.json
	browserPolicies string
)

const (
	legacyBrowserRuntimeLabel = "io.portainer.browser.runtime"
	stockImageName            = "firefox-esr"
	stockImageSource          = "https://github.com/jlesage/docker-firefox-esr"
)

// A locally mirrored image can have a different name. Check the stock layout
// on the target daemon and always start the exact image ID inspected there.
// These labels describe compatibility. The administrator must trust the image.
func browserImageSupported(labels map[string]string, volumes map[string]struct{}) bool {
	if labels["org.label-schema.name"] != stockImageName || labels["org.label-schema.vcs-url"] != stockImageSource ||
		labels[legacyBrowserRuntimeLabel] != "" || labels["io.portainer.agent"] == "true" {
		return false
	}
	// /config is covered by a tmpfs. Reject other declared volumes so Docker
	// cannot create anonymous persistent storage for the session.
	for volume := range volumes {
		if volume != "/config" {
			return false
		}
	}
	return true
}

func (b browserLaunch) config(imageID string) (*container.Config, *container.HostConfig) {
	init, pids := true, int64(b.settings.PidsLimit)
	lifetime := strconv.Itoa(int(b.lifetime() / time.Second))
	cfg := &container.Config{
		Image: imageID, User: browserUser,
		Entrypoint: []string{"/usr/bin/timeout", "-k", "2", lifetime, "/bin/sh", "-c", stockSession, "browser-session"},
		Cmd:        []string{b.url, browserPolicies, b.settings.Resolution, strconv.Itoa(b.settings.FrameRate)},
		Labels: map[string]string{
			docker.BrowserSessionLabel:      uuid.NewString(),
			"io.portainer.memory.protected": "false",
		},
	}
	host := &container.HostConfig{
		NetworkMode: container.NetworkMode("container:" + b.target),
		Init:        &init, ReadonlyRootfs: true, AutoRemove: true,
		// The stock nginx binary needs NET_BIND_SERVICE in the bounding set.
		// The worker runs as a non-root user with no-new-privileges.
		CapDrop: []string{"ALL"}, CapAdd: []string{"NET_BIND_SERVICE"}, SecurityOpt: []string{"no-new-privileges"},
		Tmpfs: map[string]string{
			"/tmp":         "size=128m,nosuid,nodev,noexec,mode=1777",
			"/config":      "size=1m,nosuid,nodev,noexec",
			"/etc/firefox": "size=64k,nosuid,nodev,noexec,mode=1777",
		},
		ShmSize: 128 << 20, LogConfig: container.LogConfig{Type: "none"},
		Resources: container.Resources{
			Memory:    int64(b.settings.MemoryMiB) << 20,
			NanoCPUs:  int64(b.settings.CPUMilli) * 1_000_000,
			PidsLimit: &pids,
		},
	}
	return cfg, host
}
