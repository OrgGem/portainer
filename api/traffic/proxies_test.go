package traffic

import (
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/docker/runtimeoptions"
	"github.com/portainer/portainer/api/traffic/protocol"
	"github.com/stretchr/testify/require"
)

func TestRenderHostModeAndAllProxyModes(t *testing.T) {
	rev := Revision{
		NetworkMode: NetworkModeHost,
		Address:     "0.0.0.0",
		Port:        80,
		HTTPSPort:   0,
		DNSServers:  "8.8.8.8, 1.1.1.1:5353",
		Marker:      "rev-host-1",
		Proxies: []ProxyRoute{
			{
				ID:             "partner-http",
				Name:           "Partner HTTPS API via HTTP",
				Kind:           ProxyKindHTTPShared,
				Host:           "api.partner.local",
				Path:           "/v1",
				HostHeader:     "api.partner.com",
				Balance:        "roundrobin",
				CheckPath:      "/health",
				Timeout:        45,
				ConnectTimeout: 4,
				Methods:        "GET,POST",
				Allow:          "172.16.0.0/12",
				Deny:           "172.16.99.0/24",
				Limit:          100,
				Window:         60,
				AccessLog:      true,
				Targets: []ProxyTarget{
					{Address: "api.partner.com", Port: 443, Weight: 100, Check: true, SSL: true, Verify: "required", SNI: "api.partner.com"},
					{Address: "10.20.0.9", Port: 8443, Weight: 50, Backup: true, Check: true, SSL: true, Verify: "none", SNI: "api.partner.com"},
				},
			},
			{
				ID:         "local-admin",
				Name:       "Localhost Published Service",
				Kind:       ProxyKindHTTPDedicated,
				ListenPort: 8090,
				Host:       "admin.local",
				Path:       "/",
				Targets: []ProxyTarget{
					{Address: "127.0.0.1", Port: 18080, Check: true},
				},
			},
			{
				ID:         "sni-partner-a",
				Name:       "Partner A TLS Passthrough",
				Kind:       ProxyKindTLSSNI,
				ListenPort: 443,
				Host:       "a.partner.com",
				Timeout:    120,
				AccessLog:  true,
				Targets: []ProxyTarget{
					{Address: "a.partner.com", Port: 443, Check: true},
				},
			},
			{
				ID:         "sni-partner-b",
				Name:       "Partner B TLS Passthrough",
				Kind:       ProxyKindTLSSNI,
				ListenPort: 443,
				Host:       "b.partner.com",
				Timeout:    60,
				Targets: []ProxyTarget{
					{Address: "b.partner.com", Port: 443, Check: false},
				},
			},
			{
				ID:         "postgres-out",
				Name:       "External Postgres",
				Kind:       ProxyKindTCPDedicated,
				ListenPort: 5432,
				Balance:    "leastconn",
				Timeout:    300,
				Allow:      "172.17.0.0/16",
				Targets: []ProxyTarget{
					{Address: "db.internal.example", Port: 5432, Weight: 100, Check: true},
				},
			},
		},
	}

	cfg, err := Render(rev)
	require.NoError(t, err)

	// Host mode omits Docker embedded DNS and binds host address/port directly.
	require.NotContains(t, cfg, "resolvers docker_dns")
	require.Contains(t, cfg, "resolvers external_dns\n  nameserver dns1 8.8.8.8:53\n  nameserver dns2 1.1.1.1:5353\n")
	require.Contains(t, cfg, "frontend ingress\n  bind 0.0.0.0:80\n")

	// Shared HTTP proxy renders inside frontend ingress + backend with Host rewrite, SSL, SNI, check-sni, external_dns.
	httpBe := proxyBackend(rev.Proxies[0])
	require.True(t, strings.HasPrefix(httpBe, "be_px_"))
	require.Contains(t, cfg, "acl h_"+httpBe+" hdr(host),field(1,:) -i api.partner.local")
	require.Contains(t, cfg, "acl p_"+httpBe+" path /v1")
	require.Contains(t, cfg, "http-request set-header Host api.partner.com")
	require.Contains(t, cfg, "option httpchk GET /health")
	require.Contains(t, cfg, "server node1 api.partner.com:443 weight 100 check inter 3s fall 2 rise 1 ssl verify required ca-file /etc/ssl/certs/ca-certificates.crt sni str(api.partner.com) check-sni api.partner.com resolvers external_dns resolve-prefer ipv4 init-addr last,libc,none")
	require.Contains(t, cfg, "server node2 10.20.0.9:8443 weight 50 backup check inter 3s fall 2 rise 1 ssl verify none sni str(api.partner.com) check-sni api.partner.com\n")

	// Dedicated HTTP proxy binds its own frontend port and omits resolvers for IP target.
	require.Contains(t, cfg, "bind 0.0.0.0:8090\n")
	require.Contains(t, cfg, "server node1 127.0.0.1:18080 weight 100 check inter 3s fall 2 rise 1\n")

	// Both TLS-SNI rules on port 443 share ONE TCP frontend with inspect-delay + req.ssl_sni matching.
	require.Equal(t, 1, strings.Count(cfg, "bind 0.0.0.0:443\n"))
	require.Contains(t, cfg, "tcp-request inspect-delay 5s")
	require.Contains(t, cfg, "tcp-request content accept if { req.ssl_hello_type 1 }")
	require.Contains(t, cfg, "use_backend "+proxyBackend(rev.Proxies[2])+" if { req.ssl_sni -i a.partner.com }")
	require.Contains(t, cfg, "use_backend "+proxyBackend(rev.Proxies[3])+" if { req.ssl_sni -i b.partner.com }")
	require.Contains(t, cfg, "timeout client 120s")

	// Dedicated TCP proxy binds port 5432 with TCP ACL and leastconn.
	require.Contains(t, cfg, "bind 0.0.0.0:5432\n")
	require.Contains(t, cfg, "tcp-request content reject unless { src 172.17.0.0/16 }")
	require.Contains(t, cfg, "server node1 db.internal.example:5432 weight 100 check inter 3s fall 2 rise 1 resolvers external_dns resolve-prefer ipv4 init-addr last,libc,none")
}

func TestRenderDefaultParseResolvConfAndBridgeSharedProxy(t *testing.T) {
	rev := Revision{
		NetworkMode: NetworkModeBridge,
		Marker:      "rev-bridge-px",
		Routes:      []Route{exampleRoute()},
		Proxies: []ProxyRoute{
			{
				ID:   "ext-api",
				Kind: ProxyKindHTTPShared,
				Host: "demo.test",
				Path: "/external",
				Targets: []ProxyTarget{
					{Address: "upstream.example.org", Port: 443, SSL: true, Check: true},
				},
			},
		},
	}

	cfg, err := Render(rev)
	require.NoError(t, err)
	require.Contains(t, cfg, "resolvers docker_dns")
	require.Contains(t, cfg, "resolvers external_dns\n  parse-resolv-conf\n")
	require.Contains(t, cfg, "bind :8080\n")
	// Longest prefix (/external) must come before catch-all (/) on the same Host.
	require.Less(t, strings.Index(cfg, "use_backend "+proxyBackend(rev.Proxies[0])), strings.Index(cfg, "use_backend "+backend(rev.Routes[0])))
}

func TestValidateProxiesRejectsInvalidAndConflictingRules(t *testing.T) {
	hostBase := Revision{NetworkMode: NetworkModeHost, Address: "0.0.0.0", Port: 80, HTTPSPort: 0, Marker: "m1"}

	// Dedicated listener rejected in bridge mode.
	bridgeRev := Revision{
		NetworkMode: NetworkModeBridge,
		Marker:      "m1",
		Proxies: []ProxyRoute{{
			ID: "tcp1", Kind: ProxyKindTCPDedicated, ListenPort: 5432,
			Targets: []ProxyTarget{{Address: "10.0.0.2", Port: 5432}},
		}},
	}
	_, err := Render(bridgeRev)
	require.ErrorContains(t, err, "host network mode")

	// Compose routes rejected in host mode.
	_, err = Render(Revision{
		NetworkMode: NetworkModeHost,
		Address:     "0.0.0.0",
		Port:        80,
		Marker:      "m1",
		Routes:      []Route{exampleRoute()},
	})
	require.ErrorContains(t, err, "bridge network mode")

	// Port collision with gateway HTTP port.
	badPort := hostBase
	badPort.Proxies = []ProxyRoute{{
		ID: "clash", Kind: ProxyKindTCPDedicated, ListenPort: 80,
		Targets: []ProxyTarget{{Address: "10.0.0.2", Port: 8080}},
	}}
	require.ErrorContains(t, validateProxies(badPort), "conflicts with the gateway HTTP port")

	// Port collision between TLS-SNI and TCP on same port.
	badMix := hostBase
	badMix.Proxies = []ProxyRoute{
		{ID: "sni1", Kind: ProxyKindTLSSNI, ListenPort: 443, Host: "a.test", Targets: []ProxyTarget{{Address: "a.test", Port: 443}}},
		{ID: "tcp1", Kind: ProxyKindTCPDedicated, ListenPort: 443, Targets: []ProxyTarget{{Address: "10.0.0.5", Port: 443}}},
	}
	require.ErrorContains(t, validateProxies(badMix), "already used")

	// Duplicate TLS-SNI hostname on same port.
	dupSNI := hostBase
	dupSNI.Proxies = []ProxyRoute{
		{ID: "sni1", Kind: ProxyKindTLSSNI, ListenPort: 443, Host: "a.test", Targets: []ProxyTarget{{Address: "a.test", Port: 443}}},
		{ID: "sni2", Kind: ProxyKindTLSSNI, ListenPort: 443, Host: "a.test", Targets: []ProxyTarget{{Address: "b.test", Port: 443}}},
	}
	require.ErrorContains(t, validateProxies(dupSNI), "duplicate TLS-SNI")

	// Injection / invalid fields.
	badHostHeader := hostBase
	badHostHeader.Proxies = []ProxyRoute{{
		ID: "inj", Kind: ProxyKindHTTPShared, Host: "a.test", HostHeader: "a.test\nhttp-request allow",
		Targets: []ProxyTarget{{Address: "a.test", Port: 80}},
	}}
	require.Error(t, validateProxies(badHostHeader))

	badTarget := hostBase
	badTarget.Proxies = []ProxyRoute{{
		ID: "inj2", Kind: ProxyKindHTTPShared, Host: "a.test",
		Targets: []ProxyTarget{{Address: "a.test check", Port: 80}},
	}}
	require.Error(t, validateProxies(badTarget))

	badSNIWithSSL := hostBase
	badSNIWithSSL.Proxies = []ProxyRoute{{
		ID: "sni-ssl", Kind: ProxyKindTLSSNI, ListenPort: 443, Host: "a.test",
		Targets: []ProxyTarget{{Address: "a.test", Port: 443, SSL: true}},
	}}
	require.Error(t, validateProxies(badSNIWithSSL))

	// Invalid DNS servers.
	badDNS := hostBase
	badDNS.DNSServers = "not-an-ip:53"
	require.Error(t, validateProxies(badDNS))
}

func TestHostModeGatewayLifecycleAndProxyHealth(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{ID: 12, Type: portainer.DockerEnvironment, URL: "unix:///var/run/docker.sock"}
	require.NoError(t, ds.Endpoint().Create(ep))

	md := newMockDocker()
	_, cli := md.server(t)

	// Reject combining host mode with a custom bridge network.
	_, err := Execute(t.Context(), ds, ep, cli, Request{
		Action: "preflight",
		HostID: md.hostID,
		Gateway: Gateway{
			NetworkMode: NetworkModeHost,
			Address:     "0.0.0.0",
			Port:        80,
			Runtime:     &runtimeoptions.Options{Network: "custom-net"},
		},
	}, 1)
	require.Error(t, err)

	// Preflight in host mode uses isolated NetworkMode="none" container and returns proof with host mode.
	gw := Gateway{
		NetworkMode: NetworkModeHost,
		Address:     "0.0.0.0",
		Port:        80,
		HTTPSPort:   0,
		DNSServers:  "8.8.8.8:53",
	}
	pre, err := Execute(t.Context(), ds, ep, cli, Request{
		Action:  "preflight",
		HostID:  md.hostID,
		Gateway: gw,
	}, 1)
	require.NoError(t, err)
	require.Equal(t, NetworkModeHost, pre.Pair.NetworkMode)
	require.Equal(t, "8.8.8.8:53", pre.Pair.DNSServers)

	// Install live host-mode gateway.
	inst, err := Execute(t.Context(), ds, ep, cli, Request{
		Action:     "install",
		HostID:     md.hostID,
		Generation: pre.Generation,
		Gateway:    gw,
		Verified:   pre.Pair,
	}, 1)
	require.NoError(t, err)
	require.Equal(t, "Synced", inst.Status)
	require.Equal(t, NetworkModeHost, inst.Pair.NetworkMode)

	md.mu.Lock()
	proxyCtr := md.containers[inst.Pair.Proxy]
	apiCtr := md.containers[inst.Pair.API]
	md.mu.Unlock()
	require.NotNil(t, proxyCtr)
	require.NotNil(t, apiCtr)
	require.Equal(t, "host", proxyCtr.networkMode)
	require.Contains(t, proxyCtr.capAdd, "CAP_NET_BIND_SERVICE")
	require.Empty(t, proxyCtr.portBindings)
	require.Equal(t, "none", apiCtr.networkMode)
	require.Empty(t, apiCtr.capAdd)

	// Apply TLS-SNI + HTTP proxy rules and verify health mapping & summary.
	proxies := []ProxyRoute{
		{
			ID:         "sni-api",
			Name:       "Partner API",
			Kind:       ProxyKindTLSSNI,
			ListenPort: 443,
			Host:       "api.partner.com",
			Targets:    []ProxyTarget{{Address: "api.partner.com", Port: 443, Check: true}},
		},
		{
			ID:         "unchecked-tcp",
			Name:       "Unchecked TCP",
			Kind:       ProxyKindTCPDedicated,
			ListenPort: 6379,
			Targets:    []ProxyTarget{{Address: "10.0.0.15", Port: 6379, Check: false}},
		},
	}

	// Save draft first.
	draftView, err := Execute(t.Context(), ds, ep, cli, Request{
		Action:     "draft",
		HostID:     md.hostID,
		Generation: inst.Generation,
		Proxies:    proxies,
	}, 1)
	require.NoError(t, err)
	require.Len(t, draftView.DraftProxies, 2)

	// Preview.
	prevView, err := Execute(t.Context(), ds, ep, cli, Request{
		Action:     "preview",
		HostID:     md.hostID,
		Generation: draftView.Generation,
		Proxies:    proxies,
	}, 1)
	require.NoError(t, err)
	require.Contains(t, prevView.Preview, "req.ssl_sni -i api.partner.com")
	require.Contains(t, prevView.Preview, "bind 0.0.0.0:6379")

	// Apply with mock stats returned by traffic-helper.
	md.mu.Lock()
	md.helperReport = protocol.Report{
		Version: 2,
		Reload:  "rel-2",
		Health: map[string]protocol.Backend{
			proxyBackend(proxies[0]): {Healthy: 1, Sessions: 3, Total: 42, Errors: 1},
			proxyBackend(proxies[1]): {Healthy: 0, Sessions: 2, Total: 10, Errors: 0},
		},
	}
	md.mu.Unlock()

	applied, err := Execute(t.Context(), ds, ep, cli, Request{
		Action:     "apply",
		HostID:     md.hostID,
		Generation: draftView.Generation,
		Proxies:    proxies,
	}, 1)
	require.NoError(t, err)
	applied.MapHealth()
	require.Equal(t, 1, applied.ProxyHealth["sni-api"].Healthy)
	require.Equal(t, uint64(42), applied.ProxyHealth["sni-api"].Total)

	sum := applied.Summary()
	require.Equal(t, 2, sum.Routes)
	require.Equal(t, 0, sum.Degraded, "proxy without Check enabled should not be flagged degraded")
	require.Equal(t, uint64(5), sum.Sessions)
	require.Equal(t, uint64(1), sum.Errors)

	// Removing gateway while active proxies exist must be rejected.
	_, err = Execute(t.Context(), ds, ep, cli, Request{
		Action:     "remove",
		HostID:     md.hostID,
		Generation: applied.Generation,
	}, 1)
	require.ErrorContains(t, err, "disable all active routes and proxy rules")

	// Disable proxies, apply, then remove succeeds.
	disabled := []ProxyRoute{proxies[0], proxies[1]}
	disabled[0].Disabled = true
	disabled[1].Disabled = true
	md.mu.Lock()
	md.helperReport = protocol.Report{Version: 3, Reload: "rel-3", Health: map[string]protocol.Backend{}}
	md.mu.Unlock()
	cleared, err := Execute(t.Context(), ds, ep, cli, Request{
		Action:     "apply",
		HostID:     md.hostID,
		Generation: applied.Generation,
		Proxies:    disabled,
	}, 1)
	require.NoError(t, err)

	_, err = Execute(t.Context(), ds, ep, cli, Request{
		Action:     "remove",
		HostID:     md.hostID,
		Generation: cleared.Generation,
	}, 1)
	require.NoError(t, err)
}
