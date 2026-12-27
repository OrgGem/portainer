package traffic

import (
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/stretchr/testify/require"
)

func TestForgetGatewayOfLostHost(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{ID: 5, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"}
	require.NoError(t, ds.Endpoint().Create(ep))
	md := newMockDocker()
	_, cli := md.server(t)

	gw := Gateway{Address: "10.30.0.5", Port: 8080}
	pre, err := Execute(t.Context(), ds, ep, cli, Request{Action: "preflight", HostID: md.hostID, Gateway: gw}, 1)
	require.NoError(t, err)
	installed, err := Execute(t.Context(), ds, ep, cli, Request{Action: "install", HostID: md.hostID, Gateway: gw, Verified: pre.Pair}, 1)
	require.NoError(t, err)

	// New outbound rules verify the upstream certificate unless told otherwise.
	rule := ProxyRoute{ID: "api", Kind: ProxyKindHTTPShared, Host: "api.test", Balance: "roundrobin", Timeout: 30, ConnectTimeout: 5, Window: 10,
		Targets: []ProxyTarget{{Address: "api.partner.test", Port: 443, Weight: 100, SSL: true}}}
	draft, err := Execute(t.Context(), ds, ep, cli, Request{Action: "draft", HostID: md.hostID, Generation: installed.Generation, Proxies: []ProxyRoute{rule}}, 1)
	require.NoError(t, err)
	require.Equal(t, "required", draft.DraftProxies[0].Targets[0].Verify)

	forget := Request{Action: "forget", HostID: md.hostID, Generation: draft.Generation}
	_, err = Execute(t.Context(), ds, ep, cli, forget, 1)
	require.ErrorContains(t, err, "use Uninstall")

	original := md.hostID
	md.mu.Lock()
	md.hostID = "reinstalled-host"
	md.mu.Unlock()

	status, err := Execute(t.Context(), ds, ep, cli, Request{Action: "status"}, 1)
	require.NoError(t, err)
	require.True(t, status.Forgettable)
	require.Equal(t, original, status.HostID)

	_, err = Execute(t.Context(), ds, ep, cli, Request{Action: "forget", HostID: "reinstalled-host", Generation: draft.Generation}, 1)
	require.ErrorContains(t, err, "refresh first")

	view, err := Execute(t.Context(), ds, ep, cli, forget, 1)
	require.NoError(t, err)
	require.Equal(t, "Not installed", view.Status)
	registered, err := ds.Endpoint().HasTrafficGateway(ep.ID)
	require.NoError(t, err)
	require.False(t, registered)
}
