package websocket

import (
	_ "embed"
	"errors"
	"strconv"
	"time"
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
	browserRuntimeLabel = "io.portainer.browser.runtime"
	stockImageName      = "firefox-esr"
	stockImageSource    = "https://github.com/jlesage/docker-firefox-esr"
)

// browserRuntime is what differs between the supported worker images. Network,
// user, filesystem and resource restrictions are the same for all of them.
type browserRuntime struct {
	entrypoint, args, bridge, capAdd []string
	tmpfs                            map[string]string
	noH264                           bool
}

// browserRuntimeFor recognises a local image. Labels only tell which layout the
// image has: the administrator chooses and trusts the image itself.
func browserRuntimeFor(labels map[string]string, volumes map[string]struct{}) (browserRuntime, error) {
	lifetime := strconv.Itoa(int(browserLifetime / time.Second))
	tmpfs := map[string]string{"/tmp": "size=128m,nosuid,nodev,noexec,mode=1777"}
	unsupported := errors.New("Install the configured browser image on this host: jlesage/firefox-esr or the Firefox ESR Companion Agent image.")

	// Companion Agent image built from this repository, with its own scripts.
	if labels[browserRuntimeLabel] == "firefox-esr-v1" && len(volumes) == 0 {
		return browserRuntime{
			entrypoint: []string{"/app/browser"},
			args:       []string{lifetime},
			bridge:     []string{"/app/browser-bridge"},
			tmpfs:      tmpfs,
		}, nil
	}

	if labels["org.label-schema.name"] != stockImageName || labels["org.label-schema.vcs-url"] != stockImageSource {
		return browserRuntime{}, unsupported
	}
	// The image declares /config. A tmpfs on it stops Docker from creating an
	// anonymous volume. Any other declared volume is refused.
	for volume := range volumes {
		if volume != "/config" {
			return browserRuntime{}, unsupported
		}
	}
	tmpfs["/config"] = "size=1m,nosuid,nodev,noexec"
	tmpfs["/etc/firefox"] = "size=64k,nosuid,nodev,noexec,mode=1777"

	return browserRuntime{
		entrypoint: []string{"/usr/bin/timeout", "-k", "2", lifetime, "/bin/sh", "-c", stockSession, "browser-session"},
		args:       []string{browserPolicies},
		bridge:     []string{"/bin/sh", "-c", stockBridge},
		// The image's nginx carries this file capability and the kernel refuses
		// to execute it unless the bounding set has it. The worker runs as a
		// non-root user with no-new-privileges, so no process ever holds it.
		capAdd: []string{"NET_BIND_SERVICE"},
		tmpfs:  tmpfs,
		noH264: true,
	}, nil
}
