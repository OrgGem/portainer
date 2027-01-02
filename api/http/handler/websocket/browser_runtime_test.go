package websocket

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/stretchr/testify/require"
)

func stockImageLabels() map[string]string {
	return map[string]string{"org.label-schema.name": stockImageName, "org.label-schema.vcs-url": stockImageSource}
}

func TestBrowserStockImageWorker(t *testing.T) {
	req := browserRequest{1, strings.Repeat("a", 64), "http://127.0.0.1:8080/;$(id)"}
	launch := browserLaunch{browserRequest: req, settings: portainer.DefaultBrowserWorkerSettings()}
	cfg, host := launch.config("sha256:stock")
	require.Equal(t, "sha256:stock", cfg.Image)
	require.Equal(t, browserUser, cfg.User)
	require.Equal(t, []string{"/usr/bin/timeout", "-k", "2", "600", "/bin/sh", "-c", stockSession, "browser-session"}, []string(cfg.Entrypoint))
	// The URL and the policies are arguments, never part of the script.
	require.Equal(t, []string{req.url, browserPolicies, "1280x720", "15"}, []string(cfg.Cmd))
	require.NotContains(t, stockSession, req.url)
	require.True(t, host.ReadonlyRootfs)
	require.Equal(t, []string{"ALL"}, []string(host.CapDrop))
	require.Equal(t, []string{"NET_BIND_SERVICE"}, []string(host.CapAdd))
	require.Equal(t, []string{"no-new-privileges"}, host.SecurityOpt)
	require.Contains(t, host.Tmpfs, "/config")
	require.Contains(t, host.Tmpfs, "/etc/firefox")
	require.Empty(t, host.Binds)

	c := container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "worker", Image: cfg.Image}, Config: cfg}
	live := *host
	live.CapAdd = []string{"CAP_NET_BIND_SERVICE"}
	c.HostConfig = &live
	require.True(t, browserWorkerMatches(c, "worker", cfg, host))

	for _, change := range []func(*container.HostConfig){
		func(h *container.HostConfig) { h.CapAdd = nil },
		func(h *container.HostConfig) { h.CapAdd = []string{"CAP_NET_BIND_SERVICE", "CAP_SYS_ADMIN"} },
		func(h *container.HostConfig) { h.CapAdd = []string{"CAP_SYS_ADMIN"} },
		func(h *container.HostConfig) { h.Tmpfs = map[string]string{"/tmp": host.Tmpfs["/tmp"]} },
	} {
		other := *host
		change(&other)
		c.HostConfig = &other
		require.False(t, browserWorkerMatches(c, "worker", cfg, host))
	}
}

func TestBrowserWorkerUsesSessionSettings(t *testing.T) {
	options := portainer.BrowserWorkerSettings{
		CPUMilli: 1250, MemoryMiB: 4096, PidsLimit: 768, SessionTimeoutMinutes: 23,
		Resolution: "1600x900", FrameRate: 20,
	}
	saved := portainer.Settings{RemoteBrowserWorker: &options}
	launch := browserLaunch{
		browserRequest: browserRequest{1, strings.Repeat("b", 64), "https://127.0.0.1:443/"},
		settings:       saved.EffectiveRemoteBrowserWorker(),
	}
	// A subsequent settings update must not alter this session's worker.
	*saved.RemoteBrowserWorker = portainer.DefaultBrowserWorkerSettings()
	cfg, host := launch.config("sha256:stock")
	require.Equal(t, 23*time.Minute, launch.lifetime())
	require.Equal(t, "1380", cfg.Entrypoint[3])
	require.Equal(t, []string{launch.url, browserPolicies, "1600x900", "20"}, []string(cfg.Cmd))
	require.Equal(t, int64(1_250_000_000), host.NanoCPUs)
	require.Equal(t, int64(4096)<<20, host.Memory)
	require.Equal(t, int64(768), *host.PidsLimit)
	require.Equal(t, container.NetworkMode("container:"+launch.target), host.NetworkMode)

	// The worker must still match every applied limit after policy admission.
	host.Memory = 1024 << 20
	host.NanoCPUs = 750_000_000
	live := *host
	c := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "worker", Image: cfg.Image, HostConfig: &live}, Config: cfg,
	}
	require.True(t, browserWorkerMatches(c, "worker", cfg, host))
	wrongPIDs := int64(512)
	live.PidsLimit = &wrongPIDs
	require.False(t, browserWorkerMatches(c, "worker", cfg, host))
}

func TestBrowserImageRecognition(t *testing.T) {
	require.True(t, browserImageSupported(stockImageLabels(), map[string]struct{}{"/config": {}}))

	legacy := map[string]string{"io.portainer.browser.runtime": "firefox-esr-v1"}
	mixed := stockImageLabels()
	mixed["io.portainer.browser.runtime"] = "firefox-esr-v1"
	agent := stockImageLabels()
	agent["io.portainer.agent"] = "true"
	for _, tc := range []struct {
		labels  map[string]string
		volumes map[string]struct{}
	}{
		{nil, nil},
		{legacy, nil},
		{mixed, nil},
		{agent, nil},
		{map[string]string{"org.label-schema.name": stockImageName}, nil},
		// The regular Firefox image is not the ESR one.
		{map[string]string{"org.label-schema.name": "firefox", "org.label-schema.vcs-url": "https://github.com/jlesage/docker-firefox"}, nil},
		{stockImageLabels(), map[string]struct{}{"/config": {}, "/data": {}}},
	} {
		require.False(t, browserImageSupported(tc.labels, tc.volumes), tc)
	}
}

type recordingStream struct{ bytes.Buffer }

func (r *recordingStream) Close() error { return nil }

func setEncodings(encodings ...int32) []byte {
	message := binary.BigEndian.AppendUint16([]byte{rfbSetEncodings, 0}, uint16(len(encodings)))
	for _, encoding := range encodings {
		message = binary.BigEndian.AppendUint32(message, uint32(encoding))
	}
	return message
}

func TestBrowserWithoutH264(t *testing.T) {
	handshake := append([]byte("RFB 003.008\n"), 1, 0)
	pixelFormat := make([]byte, 20)
	// A key event after the first SetEncodings, and one that looks like it.
	later := append([]byte{4, 1, 0, 0, 0, 0, 0, 50}, setEncodings(rfbEncodingH264)...)
	input := slices.Concat(handshake, pixelFormat, setEncodings(7, rfbEncodingH264, -239), later)
	want := slices.Concat(handshake, pixelFormat, setEncodings(7, 0, -239), later)

	// The result must not depend on how WebSocket messages split the stream.
	for _, chunk := range []int{1, 3, 13, 20, 27, len(input)} {
		out := &recordingStream{}
		filter := newWithoutH264(out)
		for part := range slices.Chunk(slices.Clone(input), chunk) {
			n, err := filter.Write(part)
			require.NoError(t, err)
			require.Equal(t, len(part), n)
		}
		require.Equal(t, want, out.Bytes(), "chunk %d", chunk)
	}

	out := &recordingStream{}
	filter := newWithoutH264(out)
	_, err := filter.Write(handshake[:12])
	require.NoError(t, err)
	require.Equal(t, handshake[:12], out.Bytes(), "the version must not be held back")

	unexpected := slices.Concat(handshake[12:], []byte{3, 0, 0, 0}, setEncodings(rfbEncodingH264))
	_, err = filter.Write(unexpected)
	require.NoError(t, err)
	require.Equal(t, slices.Concat(handshake[:12], unexpected), out.Bytes())
}

func TestBrowserSessionIsolation(t *testing.T) {
	var policy struct {
		Policies map[string]any
	}
	require.NoError(t, json.Unmarshal([]byte(browserPolicies), &policy))
	require.Equal(t, false, policy.Policies["PasswordManagerEnabled"])
	require.Equal(t, true, policy.Policies["DisableDeveloperTools"])
	require.Contains(t, stockSession, "DISPLAY=unix:/tmp/.X11-unix/X21 firefox-esr")
	require.Contains(t, stockSession, "-AcceptCutText=1 -SendCutText=0 -SetPrimary=0 -SendPrimary=0")
	require.NotContains(t, stockSession, "-noclipboard")
	require.Contains(t, stockBridge, "-unix /tmp/browser/relay.sock")
}
