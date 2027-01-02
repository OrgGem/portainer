package websocket

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func stockImageLabels() map[string]string {
	return map[string]string{"org.label-schema.name": stockImageName, "org.label-schema.vcs-url": stockImageSource}
}

func TestBrowserStockImageWorker(t *testing.T) {
	volumes := map[string]struct{}{"/config": {}}
	runtime, err := browserRuntimeFor(stockImageLabels(), volumes)
	require.NoError(t, err)

	req := browserRequest{1, strings.Repeat("a", 64), "http://127.0.0.1:8080/;$(id)"}
	cfg, host := browserConfig("sha256:stock", req, runtime)
	require.True(t, runtime.noH264)
	require.Equal(t, browserUser, cfg.User)
	require.Equal(t, []string{"/usr/bin/timeout", "-k", "2", "600", "/bin/sh", "-c", stockSession, "browser-session"}, []string(cfg.Entrypoint))
	// The URL and the policies are arguments, never part of the script.
	require.Equal(t, []string{req.url, browserPolicies}, []string(cfg.Cmd))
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

func TestBrowserImageRecognition(t *testing.T) {
	companion := map[string]string{browserRuntimeLabel: "firefox-esr-v1"}
	runtime, err := browserRuntimeFor(companion, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"/app/browser"}, runtime.entrypoint)
	require.Equal(t, []string{"/app/browser-bridge"}, runtime.bridge)
	require.Empty(t, runtime.capAdd)
	require.Len(t, runtime.tmpfs, 1)
	require.False(t, runtime.noH264)

	for _, tc := range []struct {
		labels  map[string]string
		volumes map[string]struct{}
	}{
		{nil, nil},
		{companion, map[string]struct{}{"/config": {}}},
		{map[string]string{browserRuntimeLabel: "firefox-esr-v2"}, nil},
		{map[string]string{"org.label-schema.name": stockImageName}, nil},
		// The regular Firefox image is not the ESR one.
		{map[string]string{"org.label-schema.name": "firefox", "org.label-schema.vcs-url": "https://github.com/jlesage/docker-firefox"}, nil},
		{stockImageLabels(), map[string]struct{}{"/config": {}, "/data": {}}},
	} {
		_, err := browserRuntimeFor(tc.labels, tc.volumes)
		require.Error(t, err, tc)
	}
}

type recordingStream struct {
	io.ReadWriteCloser
	bytes.Buffer
}

func (r *recordingStream) Write(p []byte) (int, error) { return r.Buffer.Write(p) }
func (r *recordingStream) Read(p []byte) (int, error)  { return r.Buffer.Read(p) }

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

// Both runtimes must restrict Firefox in the same way.
func TestBrowserPoliciesMatchCompanionImage(t *testing.T) {
	companion, err := os.ReadFile("../../../../deploy/standalone/agent/browser/policies.json")
	require.NoError(t, err)
	require.JSONEq(t, string(companion), browserPolicies)
}

// The administrator can paste into a session. A page must never be able to put
// something on the administrator's clipboard, which only Xvnc can guarantee.
func TestBrowserClipboardIsOneWay(t *testing.T) {
	companion, err := os.ReadFile("../../../../deploy/standalone/agent/browser/session.sh")
	require.NoError(t, err)
	for _, script := range []string{stockSession, string(companion)} {
		require.Contains(t, script, "-AcceptCutText=1 -SendCutText=0 -SetPrimary=0 -SendPrimary=0")
		require.NotContains(t, script, "-noclipboard")
	}
}
