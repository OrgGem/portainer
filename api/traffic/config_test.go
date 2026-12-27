package traffic

import (
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/stretchr/testify/require"
)

func exampleRoute() Route {
	return Route{Source: "7/111/web", Host: "demo.test", Path: "/", Port: 8080, Balance: "roundrobin", Timeout: 30, Window: 10}
}

func TestRoutes(t *testing.T) {
	base := exampleRoute()
	specific := base
	specific.Path = "/api"
	specific.Methods = "GET,HEAD"
	specific.Allow = "10.0.0.0/8"
	specific.Deny = "10.1.0.0/16"
	specific.Limit = 2
	disabled := base
	disabled.Host = "off.test"
	disabled.Disabled = true
	cfg, err := Render(Revision{Marker: "rev1", Routes: []Route{base, specific, disabled}})
	require.NoError(t, err)
	require.Less(t, strings.Index(cfg, "use_backend "+backend(specific)), strings.Index(cfg, "use_backend "+backend(base)))
	require.Contains(t, cfg, "path_beg /api/")
	require.Contains(t, cfg, "deny unless { method GET HEAD }")
	require.Contains(t, cfg, "deny_status 429")
	require.Contains(t, cfg, "deny if { src 10.1.0.0/16 }")
	require.NotContains(t, cfg, "off.test")
	require.Error(t, validate([]Route{base, base}))
	require.NoError(t, validate([]Route{base, disabled}))
	for _, badMarker := range []string{"", "rev 1", "rev1\nbackend evil"} {
		_, err := Render(Revision{Marker: badMarker, Routes: []Route{base}})
		require.Error(t, err)
	}
	httpsRoute := base
	httpsRoute.Certificate = strings.Repeat("a", 64)
	httpsRoute.Redirect = true
	httpsCfg, err := Render(Revision{Marker: "rev-https", HTTPSPort: 8443, Routes: []Route{httpsRoute}})
	require.NoError(t, err)
	require.Contains(t, httpsCfg, "location https://demo.test:8443%[pathq] code 308")
	require.NotContains(t, httpsCfg, "%[url]")
	for _, change := range []func(*Route){
		func(r *Route) { r.Host = "other.test\nbackend evil" },
		func(r *Route) { r.Path = "/a/" },
		func(r *Route) { r.Allow = "127.0.0.1" },
		func(r *Route) { r.Port = 65536 },
		func(r *Route) { r.Balance = "custom" },
		func(r *Route) { r.Methods = "GET\nacl" },
		func(r *Route) { r.Source = "unregistered" },
		func(r *Route) { r.Window = 0 },
	} {
		r := base
		change(&r)
		require.Error(t, validate([]Route{r}))
	}
}

func TestPathRulesCannotBeSpelledAround(t *testing.T) {
	open := exampleRoute()
	admin := open
	admin.Path, admin.Allow = "/admin", "10.0.0.0/8"
	render := func(rev Revision) string {
		t.Helper()
		rev.Marker = "rev1"
		cfg, err := Render(rev)
		require.NoError(t, err)
		return cfg
	}

	cfg := render(hydrateRevision(Revision{Routes: []Route{open, admin}}, Gateway{}))
	require.Contains(t, cfg, "expose-experimental-directives")
	require.Contains(t, cfg, "deny deny_status 400 if h_"+backend(admin)+" unsafe_path")
	require.Contains(t, cfg, "http-request deny deny_status 404 if h_"+backend(admin)+" i_"+backend(admin)+" !p_"+backend(admin)+"\n")
	// Rules read the rewritten path, and precede every backend selection.
	require.Less(t, strings.Index(cfg, "path-strip-dotdot full"), strings.Index(cfg, "unsafe_path"))
	require.Less(t, strings.LastIndex(cfg, "unsafe_path"), strings.Index(cfg, "use_backend"))

	// A running gateway keeps its applied file until the next apply.
	previous := render(Revision{Routes: []Route{open, admin}})
	require.NotContains(t, previous, "normalize-uri")
	require.NotContains(t, previous, "expose-experimental-directives")

	// An unrestricted prefix has no access rule which another letter case could miss.
	public := admin
	public.Allow = ""
	require.NotContains(t, render(Revision{GuardPaths: true, Routes: []Route{public}}), "path -i")

	// Without a path prefix there is nothing to walk around.
	require.Equal(t, render(Revision{Routes: []Route{open}}), render(Revision{GuardPaths: true, Routes: []Route{open}}))

	dedicated := ProxyRoute{Kind: ProxyKindHTTPDedicated, ListenPort: 9000, Path: "/admin", Targets: []ProxyTarget{{Address: "10.0.0.9", Port: 80}}}
	cfg = render(Revision{GuardPaths: true, NetworkMode: NetworkModeHost, Proxies: []ProxyRoute{dedicated}})
	require.Contains(t, cfg, "path-merge-slashes")
	require.Contains(t, cfg, "deny deny_status 400 if unsafe_path\n")
}

func TestGatewayOwnershipAndStackDeletion(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{ID: 1, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"}
	agent := &portainer.Endpoint{ID: 2, Type: portainer.AgentOnDockerEnvironment, URL: "tcp://agent:9001"}
	require.NoError(t, ds.Endpoint().Create(ep))
	require.NoError(t, ds.Endpoint().Create(agent))
	e := engine{ds: ds, ep: ep}
	other := engine{ds: ds, ep: agent}
	state := State{HostID: "engine-A", Pending: &Revision{Routes: []Route{exampleRoute()}}}
	require.NoError(t, e.store(&state, false))
	require.Error(t, other.store(&state, false))
	require.Error(t, ds.Endpoint().DeleteEndpoint(ep.ID))
	require.Error(t, CanDelete(ds.Connection(), 1, 7))
	require.NoError(t, CanDelete(ds.Connection(), 1, 77))
	state.Applied = *state.Pending
	state.Pending = nil
	require.NoError(t, e.store(&state, false))
	require.Error(t, CanDelete(ds.Connection(), 1, 7))
	state.Applied.Routes[0].Disabled = true
	require.NoError(t, e.store(&state, false))
	require.NoError(t, CanDelete(ds.Connection(), 1, 7))
	require.NoError(t, e.store(&state, true))
	require.NoError(t, other.store(&state, false))
	require.NoError(t, ds.Endpoint().DeleteEndpoint(ep.ID))
}
