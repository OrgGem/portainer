package traffic

import (
	"encoding/json"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/stretchr/testify/require"
)

func TestReadTopologyAppliedOnly(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	db := ds.Connection()
	route := exampleRoute()
	route.Path = "/app"
	route.AccessLog = true
	route.Canary, route.CanaryPercent, route.CanaryPort = "7/111/next", 25, 9090
	route.Certificate, route.Redirect, route.Maintenance = strings.Repeat("a", 64), true, true
	route.Header, route.HeaderValue = "X-Region", "not-public-header"
	inactive := Route{Source: "7/111/off", Host: "not-public.test", Path: "/", Port: 80, Disabled: true}
	state := State{
		Status: "Applying", OperationID: "not-public-op", HostID: "not-public-host", Generation: 7,
		Pair:     Pair{Proxy: strings.Repeat("b", 64), ProxyID: "not-public-image", Token: "not-public-token"},
		Retiring: &Pair{Token: "not-public-old"},
		Applied: Revision{
			Number: 4, Created: 1740123124, Marker: "not-public-marker", Address: "10.0.0.1", Port: 80, HTTPSPort: 443,
			Routes: []Route{route, inactive},
		},
		Pending: &Revision{Number: 5, Routes: []Route{{Host: "not-public.pending"}}},
		History: []Revision{{Number: 3, Routes: []Route{{Host: "not-public.history"}}}},
		Draft:   []Route{{Host: "not-public.draft"}},
	}
	require.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(1), &state))
	got, err := ReadTopology(db, 1)
	require.NoError(t, err)
	require.Equal(t, Topology{
		Installed: true, Status: "Applying", Revision: 4, Created: 1740123124,
		NetworkMode: "bridge", ContainerID: state.Pair.Proxy,
		Routes: []TopologyRoute{{
			ID: backend(route), Kind: "compose", Address: "10.0.0.1", Port: 80, HTTPSPort: 443,
			Host: "demo.test", Path: "/app", AccessLog: true, Redirect: true, Maintenance: true,
			Targets: []TopologyTarget{
				{StackID: 7, CreationDate: 111, Service: "web", Port: 8080, Weight: 75},
				{StackID: 7, CreationDate: 111, Service: "next", Port: 9090, Weight: 25, Canary: true},
			},
		}},
	}, got)
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "not-public")
	require.NotContains(t, string(raw), route.Certificate)
	after, err := load(db, 1)
	require.NoError(t, err)
	require.Equal(t, state, after, "reading topology must not reconcile a pending update or remove a retiring gateway")
	other, err := ReadTopology(db, 2)
	require.NoError(t, err)
	require.Equal(t, Topology{Status: "Not installed", Routes: []TopologyRoute{}}, other)
}

func TestReadTopologyProxyListeners(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	db := ds.Connection()
	cert := strings.Repeat("c", 64)
	targets := []ProxyTarget{{Address: "127.0.0.1", Port: 8001}}
	proxies := []ProxyRoute{
		{ID: "private-id", Name: "private-name", Kind: ProxyKindHTTPShared, Host: "Gateway.Test", AccessLog: true, Certificate: cert, Redirect: true, HostHeader: "private.test",
			Targets: []ProxyTarget{
				{Address: "Backend.Test", Port: 443, SSL: true, Verify: "required", SNI: "private.sni"},
				{Address: "fd00::123", Port: 8080, Weight: 30, Backup: true},
			}},
		{Kind: ProxyKindHTTPDedicated, Host: "app.test", ListenAddress: "127.0.0.1", ListenPort: 8443, Certificate: cert, Path: "/web", Targets: targets},
		{Kind: ProxyKindHTTPDedicated, ListenPort: 8081, Targets: targets},
		{Kind: ProxyKindTLSSNI, ListenPort: 9443, Host: "Partner.Test", Targets: targets},
		{Kind: ProxyKindTCPDedicated, ListenPort: 5432, Targets: targets},
		{Kind: ProxyKindHTTPShared, Host: "disabled.test", Disabled: true, Targets: targets},
	}
	state := State{
		Status: "Stopped", Pair: Pair{Token: "private-token"},
		Applied: Revision{Number: 2, Marker: "demo", NetworkMode: NetworkModeHost, Port: 80, HTTPSPort: 443, DNSServers: "8.8.8.8", Proxies: proxies},
	}
	_, err := Render(state.Applied)
	require.NoError(t, err)
	require.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(1), &state))
	got, err := ReadTopology(db, 1)
	require.NoError(t, err)
	require.Equal(t, "Stopped", got.Status)
	require.Equal(t, "host", got.NetworkMode)
	require.Len(t, got.Routes, 5)
	require.Equal(t, TopologyRoute{
		ID: proxyBackend(proxies[0]), Kind: "http_shared", Address: "0.0.0.0", Port: 80, HTTPSPort: 443,
		Host: "gateway.test", Path: "/", AccessLog: true, Redirect: true,
		Targets: []TopologyTarget{
			{Address: "backend.test", Port: 443, Weight: 100, TLS: true},
			{Address: "fd00::123", Port: 8080, Weight: 30, Backup: true},
		},
	}, got.Routes[0])
	require.Equal(t, "127.0.0.1", got.Routes[1].Address)
	require.Equal(t, 8443, got.Routes[1].HTTPSPort)
	require.Zero(t, got.Routes[1].Port)
	require.Equal(t, "/web", got.Routes[1].Path)
	require.Equal(t, 8081, got.Routes[2].Port)
	require.Zero(t, got.Routes[2].HTTPSPort)
	require.Equal(t, "tls_sni", got.Routes[3].Kind)
	require.Equal(t, "partner.test", got.Routes[3].Host)
	require.Empty(t, got.Routes[3].Path)
	require.Equal(t, 9443, got.Routes[3].Port)
	require.Equal(t, "tcp_dedicated", got.Routes[4].Kind)
	require.Equal(t, 5432, got.Routes[4].Port)
	require.Empty(t, got.Routes[4].Host)
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	for _, forbidden := range []string{"private", cert, "8.8.8.8", "disabled.test"} {
		require.NotContains(t, string(raw), forbidden)
	}
}

func TestTopologyDropsInvalidPublicData(t *testing.T) {
	for _, change := range []func(*Route){
		func(r *Route) { r.Host = "user:password@host.test" },
		func(r *Route) { r.Path = "/foo?access_token=private" },
		func(r *Route) { r.Source = "1/2/app/user:password" },
		func(r *Route) { r.Source = "999999999999999999999999/2/app" },
		func(r *Route) { r.Canary = "7/222/next" },
	} {
		route := exampleRoute()
		change(&route)
		row, err := composeTopology(Revision{}, route)
		require.ErrorIs(t, err, errInvalidTopology)
		require.Empty(t, row)
	}
	for _, change := range []func(*ProxyRoute){
		func(p *ProxyRoute) { p.Path = "/bad?secret" },
		func(p *ProxyRoute) { p.Host = "user:password@host.test" },
		func(p *ProxyRoute) { p.Targets[0].Address = "https://user:password@host.test" },
	} {
		p := ProxyRoute{Kind: ProxyKindHTTPShared, Host: "site.test", Targets: []ProxyTarget{{Address: "host.test", Port: 80}}}
		change(&p)
		row, err := proxyTopology(Revision{}, p)
		require.ErrorIs(t, err, errInvalidTopology)
		require.Empty(t, row)
	}
}

func TestReadTopologyLegacyBindingAndZeroShare(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	db := ds.Connection()
	route := exampleRoute()
	route.Canary, route.CanaryPort = "7/111/next", 8002
	state := State{
		Status:  "Synced",
		Pair:    Pair{Token: "private-token", Gateway: Gateway{Address: "10.88.0.1", Port: 17080}},
		Applied: Revision{Number: 1, Routes: []Route{route}},
	}
	for _, percent := range []int{0, 100} {
		state.Applied.Routes[0].CanaryPercent = percent
		require.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(1), &state))
		got, err := ReadTopology(db, 1)
		require.NoError(t, err)
		require.Len(t, got.Routes, 1)
		require.Equal(t, "10.88.0.1", got.Routes[0].Address)
		require.Equal(t, 17080, got.Routes[0].Port)
		require.Len(t, got.Routes[0].Targets, 2)
		require.Equal(t, 100-percent, got.Routes[0].Targets[0].Weight)
		require.Equal(t, percent, got.Routes[0].Targets[1].Weight)
	}
}

func TestReadTopologyHistoryUsesOnlyPublicAppliedRevisions(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	db := ds.Connection()
	key := portainer.TrafficKey(1)
	old := exampleRoute()
	old.Header, old.HeaderValue, old.AccessLog = "X-Region", "private-header", true
	old.Certificate = strings.Repeat("a", 64)
	current := old
	current.Port = 9443
	state := State{
		Status: "Applying", Pair: Pair{Token: "private-token", Proxy: "gateway"},
		Applied: Revision{Number: 4, Created: 400, Address: "10.0.0.1", Port: 9001, Routes: []Route{current}},
		Pending: &Revision{Number: 5, Routes: []Route{{Host: "private.pending"}}},
		Draft:   []Route{{Host: "private.draft"}},
		History: []Revision{
			{Number: 4, Marker: "private-history"},
			{Number: 3, Created: 300, Address: "10.0.0.2", Port: 9002, Routes: []Route{old, {Host: "private.disabled", Disabled: true}},
				Marker: "private-marker", Hash: "private-hash", Deployments: map[string]string{"1": "private-commit"},
				Proxies: []ProxyRoute{{ID: "private-proxy", Kind: ProxyKindHTTPShared, Host: "example.net", HostHeader: "private.host", Targets: []ProxyTarget{{Address: "example.org", Port: 443, SSL: true, SNI: "private.sni"}}}}},
			{Number: 2, Created: 200},
		},
	}
	require.NoError(t, db.UpdateObject(portainer.TrafficBucket, key, &state))
	got, err := ReadTopologyHistory(db, 1)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, 4, got[0].Revision)
	require.Equal(t, 9443, got[0].Routes[0].Targets[0].Port)
	require.Equal(t, "gateway", got[0].ContainerID)
	require.Equal(t, 3, got[1].Revision)
	require.Equal(t, int64(300), got[1].Created)
	require.Empty(t, got[1].ContainerID)
	require.Len(t, got[1].Routes, 2)
	require.Equal(t, "10.0.0.2", got[1].Routes[0].Address)
	require.Equal(t, 9002, got[1].Routes[0].Port)
	require.Equal(t, "example.org", got[1].Routes[1].Targets[0].Address)
	require.Equal(t, 2, got[2].Revision)
	require.Equal(t, []TopologyRoute{}, got[2].Routes)
	data, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(data), "private")
	require.NotContains(t, string(data), old.Certificate)
	after, err := load(db, 1)
	require.NoError(t, err)
	require.Equal(t, state, after)
	other, err := ReadTopologyHistory(db, 2)
	require.NoError(t, err)
	require.Equal(t, []Topology{}, other)
}

func TestReadTopologyHistoryBoundedAndCurrentFirst(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	db := ds.Connection()
	state := State{Pair: Pair{Token: "private"}, Applied: Revision{Number: 35}}
	for n := 37; n > 0; n-- {
		state.History = append(state.History, Revision{Number: n}, Revision{Number: n})
	}
	require.NoError(t, db.UpdateObject(portainer.TrafficBucket, portainer.TrafficKey(1), &state))
	got, err := ReadTopologyHistory(db, 1)
	require.NoError(t, err)
	require.Len(t, got, 20)
	for i, row := range got {
		require.Equal(t, 35-i, row.Revision)
	}
}
