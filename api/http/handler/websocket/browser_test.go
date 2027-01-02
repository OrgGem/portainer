package websocket

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/gorilla/websocket"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/internal/testhelpers"
	"github.com/stretchr/testify/require"
)

func TestBrowserDestination(t *testing.T) {
	id := strings.Repeat("b", 64)
	q := "endpointId=3&id=" + id + "&protocol=https&port=443"
	b, err := parseBrowserRequest(q)
	require.NoError(t, err)
	require.Equal(t, browserRequest{3, id, "https://127.0.0.1:443/"}, b)
	b, err = parseBrowserRequest(q + "&path=%2Fui%2Flogin.html")
	require.NoError(t, err)
	require.Equal(t, "https://127.0.0.1:443/ui/login.html", b.url)
	for _, bad := range []string{
		"&path=//outside", "&path=%5C%5Cexample", "&path=/x%0a", "&path=/a%23anchor",
		"&path=/%3Ftoken", "&path=/" + strings.Repeat("a", 512), "&host=example",
		"&CPUMilli=4000", "&SessionTimeoutMinutes=60", "&Resolution=1600x900",
		"&image=untrusted", "&token=abc", "&port=80", "&path=/&path=/a", "&path=%zz",
	} {
		_, err := parseBrowserRequest(q + bad)
		require.Error(t, err, bad)
	}
	for field, value := range map[string]string{id: id[:12], "https": "file", "443": "65536", "port=443": "port=0", "endpointId=3": "endpointId=0"} {
		_, err := parseBrowserRequest(strings.Replace(q, field, value, 1))
		require.Error(t, err)
	}
}

func TestBrowserAdminAndOriginBeforeDocker(t *testing.T) {
	h := &Handler{DataStore: testhelpers.NewDatastore(testhelpers.WithSettingsService(&portainer.Settings{}))}
	t.Setenv(portainer.RemoteBrowserImageEnvVar, "")
	for _, tc := range []struct {
		origin string
		role   portainer.UserRole
		status int
	}{
		{"https://portainer.test", portainer.AdministratorRole, 404},
		{"https://portainer.test", portainer.StandardUserRole, 403},
		{"", portainer.AdministratorRole, 403},
		{"http://portainer.test", portainer.AdministratorRole, 403},
		{"https://portainer.test:8888", portainer.AdministratorRole, 403},
		{"https://user@portainer.test", portainer.AdministratorRole, 403},
		{"https://evil.test", portainer.AdministratorRole, 403},
	} {
		r := httptest.NewRequest(http.MethodGet, "https://portainer.test/websocket/browser", nil)
		r.Header.Set("Origin", tc.origin)
		r = r.WithContext(security.StoreTokenData(r, &portainer.TokenData{ID: 2, Role: tc.role}))
		got := h.websocketBrowser(httptest.NewRecorder(), r)
		require.Equal(t, tc.status, got.StatusCode, tc.origin)
		r.Header.Add("Origin", "https://portainer.test")
		require.False(t, sameBrowserOrigin(r))
	}
}

func TestBrowserRejectsInvalidStoredWorkerBeforeDocker(t *testing.T) {
	settings := &portainer.Settings{RemoteBrowserImage: "stock", RemoteBrowserWorker: &portainer.BrowserWorkerSettings{}}
	h := &Handler{DataStore: testhelpers.NewDatastore(testhelpers.WithSettingsService(settings))}
	r := httptest.NewRequest(http.MethodGet, "https://portainer.test/websocket/browser?endpointId=3&id="+strings.Repeat("a", 64)+"&protocol=http&port=80", nil)
	r.Header.Set("Origin", "https://portainer.test")
	r = r.WithContext(security.StoreTokenData(r, &portainer.TokenData{ID: 2, Role: portainer.AdministratorRole}))
	got := h.websocketBrowser(httptest.NewRecorder(), r)
	require.Equal(t, http.StatusInternalServerError, got.StatusCode)
}

func TestBrowserHostLimits(t *testing.T) {
	info := system.Info{ID: "docker", OSType: "linux", CgroupDriver: "systemd", MemoryLimit: true, CPUCfsPeriod: true, CPUCfsQuota: true, PidsLimit: true}
	info.Swarm.LocalNodeState = swarm.LocalNodeStateInactive
	require.True(t, browserHostSupported(info))
	for _, change := range []func(*system.Info){
		func(i *system.Info) { i.CgroupDriver = "none" },
		func(i *system.Info) { i.MemoryLimit = false },
		func(i *system.Info) { i.CPUCfsQuota = false },
		func(i *system.Info) { i.PidsLimit = false },
		func(i *system.Info) { i.Swarm.LocalNodeState = swarm.LocalNodeStateActive },
		func(i *system.Info) { i.OSType = "windows" },
	} {
		other := info
		change(&other)
		require.False(t, browserHostSupported(other))
	}
	const browserMemory = 1024 << 20
	for _, total := range []int64{2 << 30, 32 << 30} {
		headroom := max(total/10, 512<<20)
		m := resourcemetrics.MemorySnapshot{Total: total, Available: headroom + browserMemory}
		require.True(t, browserHasHeadroom(m, browserMemory))
		m.Available--
		require.False(t, browserHasHeadroom(m, browserMemory))
		m.Available = headroom
		require.True(t, browserHasHeadroom(m, 0))
		m.Available--
		require.False(t, browserHasHeadroom(m, 0))
	}
}

func TestBrowserTargetAndWorker(t *testing.T) {
	id := strings.Repeat("a", 64)
	app := func() container.InspectResponse {
		return container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{
			ID: id, HostConfig: &container.HostConfig{NetworkMode: "none"}, State: &container.State{StartedAt: "now", Running: true}},
			Config: &container.Config{Labels: map[string]string{}}}
	}
	require.True(t, browserTargetAllowed(app(), id))
	require.False(t, browserTargetAllowed(app(), id[:12]))
	require.False(t, browserTargetAllowed(container.InspectResponse{}, id))
	for _, change := range []func(container.InspectResponse){
		func(c container.InspectResponse) { c.HostConfig.NetworkMode = "host" },
		func(c container.InspectResponse) { c.HostConfig.NetworkMode = "container:other" },
		func(c container.InspectResponse) { c.HostConfig.Privileged = true },
		func(c container.InspectResponse) { c.State.Running = false },
		func(c container.InspectResponse) { c.State.Paused = true },
		func(c container.InspectResponse) { c.Config.Labels["io.portainer.memory.protected"] = "true" },
		func(c container.InspectResponse) { c.Config.Labels["io.portainer.traffic.owner"] = "1" },
		func(c container.InspectResponse) { c.Config.Labels["io.portainer.browser.runtime"] = "firefox-esr-v1" },
		func(c container.InspectResponse) { c.Config.Labels["io.portainer.agent"] = "true" },
	} {
		c := app()
		change(c)
		require.False(t, browserTargetAllowed(c, id))
	}
	c := app()
	c.Mounts = []container.MountPoint{{Source: "/var/run/docker.sock"}}
	require.False(t, browserTargetAllowed(c, id))
	req := browserRequest{1, id, "http://127.0.0.1:8080/"}
	launch := browserLaunch{browserRequest: req, settings: portainer.DefaultBrowserWorkerSettings()}
	cfg, host := launch.config("sha256:stock")
	require.Equal(t, container.NetworkMode("container:"+id), host.NetworkMode)
	require.Empty(t, host.Binds)
	require.Empty(t, host.PortBindings)
	require.Empty(t, cfg.Env)
	require.Equal(t, []string{req.url, browserPolicies, "1280x720", "15"}, []string(cfg.Cmd))
	require.Equal(t, int64(768<<20), host.Memory)
	require.Equal(t, int64(500_000_000), host.NanoCPUs)
	require.Equal(t, int64(512), *host.PidsLimit)
	require.True(t, docker.IsManagedInfrastructureSummary(container.Summary{Labels: cfg.Labels}))
	live := *host
	c = container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "worker", Image: cfg.Image, HostConfig: &live}, Config: cfg}
	require.True(t, docker.IsManagedInfrastructureContainer(c))
	require.True(t, browserWorkerMatches(c, "worker", cfg, host))
	require.False(t, browserTargetAllowed(c, "worker"))
	other, _ := launch.config(cfg.Image)
	require.False(t, browserWorkerMatches(c, "worker", other, host))
	for _, change := range []func(*container.HostConfig){
		func(h *container.HostConfig) { h.Memory = 0 },
		func(h *container.HostConfig) { h.NanoCPUs = 0 },
		func(h *container.HostConfig) { h.PidsLimit = nil },
		func(h *container.HostConfig) { h.AutoRemove = false },
		func(h *container.HostConfig) { h.Binds = []string{"/:/host"} },
		func(h *container.HostConfig) { h.SecurityOpt = nil },
		func(h *container.HostConfig) { h.CapDrop = nil },
		func(h *container.HostConfig) { h.ReadonlyRootfs = false },
		func(h *container.HostConfig) { h.NetworkMode = "bridge" },
	} {
		live = *host
		change(&live)
		require.False(t, browserWorkerMatches(c, "worker", cfg, host))
	}
}

func TestBrowserDockerFrames(t *testing.T) {
	var frames, dst bytes.Buffer
	_, _ = stdcopy.NewStdWriter(&frames, stdcopy.Stderr).Write([]byte("not RFB"))
	_, _ = stdcopy.NewStdWriter(&frames, stdcopy.Stdout).Write(bytes.Repeat([]byte("a"), 128<<10))
	require.ErrorIs(t, copyBrowserOutput(&dst, &frames), io.EOF)
	require.Equal(t, 128<<10, dst.Len())
	for _, bad := range [][]byte{{1, 0, 0, 0, 255, 255, 255, 255}, {0, 0, 0, 0, 0, 0, 0, 0}, {1, 0, 0, 0, 0, 0, 0, 5, 1}} {
		require.Error(t, copyBrowserOutput(&dst, bytes.NewReader(bad)))
	}
}

func TestBrowserProxyBidirectional(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, b := net.Pipe()
	defer b.Close()
	require.NoError(t, b.SetDeadline(time.Now().Add(5*time.Second)))
	result := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			result <- err
			return
		}
		defer conn.Close()
		result <- proxyBrowser(ctx, conn, a, func(context.Context) error { return nil })
	}))
	defer srv.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	require.NoError(t, err)
	defer ws.Close()
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = stdcopy.NewStdWriter(b, stdcopy.Stdout).Write([]byte("RFB 003.008\n"))
	require.NoError(t, err)
	typ, data, err := ws.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, typ)
	require.Equal(t, "RFB 003.008\n", string(data))
	require.NoError(t, ws.WriteMessage(websocket.BinaryMessage, []byte{0, 1, 255}))
	buf := make([]byte, 3)
	_, err = io.ReadFull(b, buf)
	require.NoError(t, err)
	require.Equal(t, []byte{0, 1, 255}, buf)
	cancel()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("browser session did not close")
	}
	_, err = b.Read(buf)
	require.ErrorIs(t, err, io.EOF)
}
