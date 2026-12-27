package traffic

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	NetworkModeBridge = "bridge"
	NetworkModeHost   = "host"

	ProxyKindHTTPShared    = "http_shared"
	ProxyKindHTTPDedicated = "http_dedicated"
	ProxyKindTLSSNI        = "tls_sni"
	ProxyKindTCPDedicated  = "tcp_dedicated"
)

// JSON TCP access log matching the Vector haproxy template schema.
const tcpAccessLogFormat = `  log stdout format raw local0
  log-format '{"client_ip":"%ci","method":"TCP","path":"%[var(sess.sni),json(utf8s)]","status":0,"bytes":%B,"duration_ms":%Tt,"target":"%[var(sess.target),json(utf8s)]","backend":"%b"}'
  tcp-request content set-log-level silent
`

type ProxyTarget struct {
	Address string
	Port    int
	Weight  int    `json:",omitempty"`
	Backup  bool   `json:",omitempty"`
	Check   bool   `json:",omitempty"`
	SSL     bool   `json:",omitempty"`
	Verify  string `json:",omitempty"`
	SNI     string `json:",omitempty"`
}

type ProxyRoute struct {
	ID             string        `json:",omitempty"`
	Name           string        `json:",omitempty"`
	Kind           string
	ListenAddress  string        `json:",omitempty"`
	ListenPort     int           `json:",omitempty"`
	Host           string        `json:",omitempty"`
	Path           string        `json:",omitempty"`
	Certificate    string        `json:",omitempty"`
	Redirect       bool          `json:",omitempty"`
	HostHeader     string        `json:",omitempty"`
	Balance        string        `json:",omitempty"`
	CheckPath      string        `json:",omitempty"`
	Timeout        int           `json:",omitempty"`
	ConnectTimeout int           `json:",omitempty"`
	Methods        string        `json:",omitempty"`
	Allow          string        `json:",omitempty"`
	Deny           string        `json:",omitempty"`
	Limit          int           `json:",omitempty"`
	Window         int           `json:",omitempty"`
	AccessLog      bool          `json:",omitempty"`
	Disabled       bool          `json:",omitempty"`
	Targets        []ProxyTarget
}

var (
	proxyIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	hostHeaderPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*(:[0-9]{1,5})?$`)
	awsIPv6IMDS       = netip.MustParseAddr("fd00:ec2::254")
	// inet_aton forms such as 2852039166, 0xa9fea9fe or 169.254.43518 resolve
	// to IPv4 addresses that the address checks would never see.
	numericHostPattern = regexp.MustCompile(`^(0x[0-9a-f]*|[0-9]+)(\.(0x[0-9a-f]*|[0-9]+)){0,3}\.?$`)
)

func (g Gateway) EffectiveNetworkMode() string {
	if strings.EqualFold(strings.TrimSpace(g.NetworkMode), NetworkModeHost) {
		return NetworkModeHost
	}
	return NetworkModeBridge
}

func (r Revision) EffectiveNetworkMode() string {
	if strings.EqualFold(strings.TrimSpace(r.NetworkMode), NetworkModeHost) {
		return NetworkModeHost
	}
	return NetworkModeBridge
}

func (r Revision) EffectiveAddress() string {
	if strings.TrimSpace(r.Address) != "" {
		return strings.TrimSpace(r.Address)
	}
	return "0.0.0.0"
}

func (r Revision) EffectivePort() int {
	if r.Port > 0 {
		return r.Port
	}
	return 8080
}

func hydrateRevision(rev Revision, g Gateway) Revision {
	rev.GuardPaths = true
	rev.NetworkMode = g.NetworkMode
	rev.Address = g.Address
	rev.Port = g.Port
	rev.HTTPSPort = g.HTTPSPort
	rev.DNSServers = g.DNSServers
	return rev
}

func parseStrictIP(raw string) (netip.Addr, bool) {
	if strings.ContainsRune(raw, '%') {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil || !addr.IsValid() || addr.Zone() != "" {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func parseDNSServers(raw string) ([]string, error) {
	items := list(raw)
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) > 8 {
		return nil, errors.New("enter at most 8 outbound DNS servers")
	}
	out := make([]string, 0, len(items))
	seen := map[string]bool{}
	for _, entry := range items {
		if strings.ContainsAny(entry, "\r\n\t ;#%") {
			return nil, errors.New("enter valid DNS server IP[:port] entries (up to 8)")
		}
		host := entry
		port := 53
		if strings.Count(entry, ":") == 1 || (strings.HasPrefix(entry, "[") && strings.Contains(entry, "]:")) {
			h, p, err := net.SplitHostPort(entry)
			if err != nil {
				return nil, errors.New("enter valid DNS server IP[:port] entries (up to 8)")
			}
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return nil, errors.New("enter valid DNS server IP[:port] entries (up to 8)")
			}
			host = h
			port = n
		}
		addr, ok := parseStrictIP(host)
		if !ok || addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
			return nil, errors.New("enter valid DNS server IP[:port] entries (up to 8)")
		}
		formatted := net.JoinHostPort(addr.String(), strconv.Itoa(port))
		if !seen[formatted] {
			seen[formatted] = true
			out = append(out, formatted)
		}
	}
	return out, nil
}

func isValidHostBindAddr(raw string) bool {
	addr, ok := parseStrictIP(raw)
	if !ok || !addr.Is4() {
		return false
	}
	return addr.IsPrivate() || addr.IsUnspecified() || addr.IsLoopback()
}

func addressesOverlap(a, b string) bool {
	return a == b || a == "0.0.0.0" || b == "0.0.0.0"
}

// defaultUpstreamVerify makes a new rule verify the upstream certificate unless
// "none" is chosen explicitly. Saved revisions keep rendering as before.
func defaultUpstreamVerify(rules []ProxyRoute) {
	for i := range rules {
		for j := range rules[i].Targets {
			if t := &rules[i].Targets[j]; t.SSL && t.Verify == "" {
				t.Verify = "required"
			}
		}
	}
}

func isIPLiteral(host string) bool {
	_, ok := parseStrictIP(host)
	return ok
}

func canonicalTargetAddress(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if addr, ok := parseStrictIP(trimmed); ok {
		return addr.String()
	}
	return strings.ToLower(trimmed)
}

func effectiveProxyPath(p ProxyRoute) string {
	if p.Path == "" {
		return "/"
	}
	return p.Path
}

func effectiveProxyBalance(p ProxyRoute) string {
	if p.Balance == "" {
		return "roundrobin"
	}
	return p.Balance
}

func effectiveProxyTimeout(p ProxyRoute) int {
	if p.Timeout <= 0 {
		return 30
	}
	return p.Timeout
}

func effectiveProxyConnectTimeout(p ProxyRoute) int {
	if p.ConnectTimeout <= 0 {
		return 5
	}
	return p.ConnectTimeout
}

func effectiveProxyWindow(p ProxyRoute) int {
	if p.Window <= 0 {
		return 10
	}
	return p.Window
}

func effectiveListenAddress(p ProxyRoute, rev Revision) string {
	if strings.TrimSpace(p.ListenAddress) != "" {
		return strings.TrimSpace(p.ListenAddress)
	}
	return rev.EffectiveAddress()
}

func proxyKey(p ProxyRoute) string {
	if p.ID != "" {
		return p.ID
	}
	return fmt.Sprintf("%s|%s:%d|%s%s", p.Kind, p.ListenAddress, p.ListenPort, strings.ToLower(p.Host), effectiveProxyPath(p))
}

// proxyBackend uses the "be_" prefix so traffic-helper's stats parser collects
// healthy server counts, sessions, totals, and errors automatically.
func proxyBackend(p ProxyRoute) string {
	return fmt.Sprintf("be_px_%x", sha256.Sum256([]byte(proxyKey(p))))[:19]
}

func proxyFrontendName(kind, addr string, port int) string {
	prefix := "fe_px_"
	switch kind {
	case ProxyKindHTTPDedicated:
		prefix += "http_"
	case ProxyKindTLSSNI:
		prefix += "sni_"
	case ProxyKindTCPDedicated:
		prefix += "tcp_"
	}
	tag := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s|%s:%d", kind, addr, port))))[:8]
	return fmt.Sprintf("%s%d_%s", prefix, port, tag)
}

func proxyNeedsExternalDNS(proxies []ProxyRoute) bool {
	for _, p := range proxies {
		if p.Disabled {
			continue
		}
		for _, t := range p.Targets {
			if !isIPLiteral(strings.TrimSpace(t.Address)) {
				return true
			}
		}
	}
	return false
}

// proxyHasHealthCheck returns true only when every active (non-backup) target
// has health checks enabled, preventing false Degraded status on mixed pools.
func proxyHasHealthCheck(p ProxyRoute) bool {
	hasPrimary := false
	for _, t := range p.Targets {
		if t.Backup {
			continue
		}
		hasPrimary = true
		if !t.Check {
			return false
		}
	}
	if hasPrimary {
		return true
	}
	return len(p.Targets) > 0 && !slices.ContainsFunc(p.Targets, func(t ProxyTarget) bool { return !t.Check })
}

func maxSharedHTTPTimeout(rev Revision) int {
	maxTimeout := 60
	for _, r := range rev.Routes {
		if !r.Disabled && r.Timeout > maxTimeout {
			maxTimeout = r.Timeout
		}
	}
	for _, p := range rev.Proxies {
		if !p.Disabled && p.Kind == ProxyKindHTTPShared {
			if t := effectiveProxyTimeout(p); t > maxTimeout {
				maxTimeout = t
			}
		}
	}
	return maxTimeout
}

func dedicatedProxyBinds(rev Revision) []portBind {
	seen := map[string]bool{}
	var out []portBind
	for _, p := range rev.Proxies {
		if p.Disabled || p.Kind == ProxyKindHTTPShared || p.ListenPort <= 0 {
			continue
		}
		addr := effectiveListenAddress(p, rev)
		k := fmt.Sprintf("%s:%d", addr, p.ListenPort)
		if !seen[k] {
			seen[k] = true
			out = append(out, portBind{addr: addr, port: p.ListenPort})
		}
	}
	return out
}

func validateProxies(rev Revision) error {
	if len(rev.Proxies) > 32 {
		return errors.New("maximum 32 inbound/outbound proxy rules per gateway")
	}
	if _, err := parseDNSServers(rev.DNSServers); err != nil {
		return err
	}
	isHostMode := rev.EffectiveNetworkMode() == NetworkModeHost

	// Track active shared HTTP (host, path) pairs from Compose routes as well.
	sharedKeys := map[string]bool{}
	ingressHasHTTPS := false
	for _, r := range rev.Routes {
		if r.Disabled {
			continue
		}
		sharedKeys[strings.ToLower(r.Host)+" "+r.Path] = true
		if r.Certificate != "" {
			ingressHasHTTPS = true
		}
	}
	for _, p := range rev.Proxies {
		if !p.Disabled && p.Kind == ProxyKindHTTPShared && p.Certificate != "" {
			ingressHasHTTPS = true
		}
	}

	type listenerClaim struct {
		kind string
		addr string
		port int
	}
	var claims []listenerClaim
	seenKeys := map[string]bool{}
	seenSNI := map[string]bool{}
	seenDedicatedHTTP := map[string]bool{}
	dedicatedCertByHost := map[string]string{}
	dedicatedTLSByListener := map[string]bool{}

	ingressAddr := rev.EffectiveAddress()
	ingressPort := rev.EffectivePort()

	for _, p := range rev.Proxies {
		if p.ID != "" && !proxyIDPattern.MatchString(p.ID) {
			return errors.New("proxy rule ID must use letters, digits, dots, hyphens or underscores")
		}
		if len(p.Name) > 80 || strings.ContainsAny(p.Name, "\r\n") {
			return errors.New("invalid proxy rule name")
		}
		key := proxyKey(p)
		if seenKeys[key] {
			return errors.New("duplicate proxy rule identity")
		}
		seenKeys[key] = true

		switch p.Kind {
		case ProxyKindHTTPShared, ProxyKindHTTPDedicated, ProxyKindTLSSNI, ProxyKindTCPDedicated:
		default:
			return errors.New("select HTTP shared, HTTP dedicated, TLS-SNI passthrough, or dedicated TCP proxy mode")
		}

		if !p.Disabled && p.Kind != ProxyKindHTTPShared && !isHostMode {
			return errors.New("dedicated HTTP/TCP and TLS-SNI proxy listeners require host network mode")
		}

		bal := effectiveProxyBalance(p)
		if bal != "roundrobin" && bal != "leastconn" {
			return errors.New("invalid proxy load-balancing algorithm")
		}
		if p.Timeout < 0 || p.Timeout > 3600 || p.ConnectTimeout < 0 || p.ConnectTimeout > 60 || p.Limit < 0 || p.Limit > 1000000 || p.Window < 0 || p.Window > 3600 {
			return errors.New("invalid proxy timeout or rate limit policy")
		}
		for _, v := range append(list(p.Allow), list(p.Deny)...) {
			if _, err := netip.ParsePrefix(v); err != nil {
				return errors.New("use CIDR notation for proxy address policies")
			}
		}

		if len(p.Targets) == 0 || len(p.Targets) > 8 {
			return errors.New("configure 1 to 8 outbound targets per proxy rule")
		}
		for _, t := range p.Targets {
			addr := strings.TrimSpace(t.Address)
			if addr == "" || strings.ContainsAny(addr, " \t\r\n;#%()\"'\\") {
				return errors.New("enter a valid outbound IP address or hostname")
			}
			isIP := false
			if parsedIP, ok := parseStrictIP(addr); ok {
				isIP = true
				if parsedIP.IsUnspecified() || parsedIP.IsMulticast() || parsedIP.IsLinkLocalUnicast() || parsedIP.IsLinkLocalMulticast() || parsedIP == awsIPv6IMDS {
					return errors.New("link-local, metadata, unspecified, and multicast target addresses are not allowed")
				}
				if parsedIP.IsLoopback() && !isHostMode {
					return errors.New("loopback target addresses require host network mode")
				}
			} else {
				lower := strings.ToLower(addr)
				if len(lower) > 253 || !domain.MatchString(lower) || numericHostPattern.MatchString(lower) {
					return errors.New("enter a valid outbound IP address or hostname")
				}
			}
			if t.Port < 1 || t.Port > 65535 || t.Weight < 0 || t.Weight > 256 {
				return errors.New("invalid outbound target port or weight")
			}
			if t.Verify != "" && t.Verify != "none" && t.Verify != "required" {
				return errors.New("outbound TLS verification must be none or required")
			}
			if t.SNI != "" {
				sni := strings.ToLower(t.SNI)
				if len(sni) > 253 || !domain.MatchString(sni) {
					return errors.New("invalid outbound TLS SNI hostname")
				}
			}
			if p.Kind == ProxyKindTLSSNI {
				if t.SSL || t.SNI != "" || t.Verify != "" {
					return errors.New("TLS-SNI passthrough forwards encrypted TLS directly without re-encrypting upstream")
				}
			} else if !t.SSL && (t.Verify != "" || t.SNI != "") {
				return errors.New("upstream TLS verify and SNI require Upstream SSL to be enabled")
			} else if t.SSL && t.Verify == "required" && isIP && strings.TrimSpace(t.SNI) == "" {
				return errors.New("enter an Upstream SNI hostname when TLS verification is required for an IP target")
			}
		}

		isHTTP := p.Kind == ProxyKindHTTPShared || p.Kind == ProxyKindHTTPDedicated
		if isHTTP {
			path := effectiveProxyPath(p)
			if !pathPattern.MatchString(path) {
				return errors.New("invalid HTTP proxy path prefix")
			}
			if len(path) > 1 && strings.HasSuffix(path, "/") {
				return errors.New("remove trailing slash from proxy path prefix")
			}
			if p.CheckPath != "" && !pathPattern.MatchString(p.CheckPath) {
				return errors.New("invalid HTTP health check path")
			}
			if p.HostHeader != "" {
				if len(p.HostHeader) > 259 || !hostHeaderPattern.MatchString(p.HostHeader) {
					return errors.New("invalid outbound Host header rewrite")
				}
				if idx := strings.LastIndexByte(p.HostHeader, ':'); idx > 0 {
					portNum, err := strconv.Atoi(p.HostHeader[idx+1:])
					if err != nil || portNum < 1 || portNum > 65535 {
						return errors.New("invalid port in outbound Host header")
					}
				}
			}
			for _, m := range list(p.Methods) {
				if !methodPattern.MatchString(m) {
					return errors.New("unsupported HTTP method in proxy rule")
				}
			}
			if p.Certificate != "" && !certID.MatchString(p.Certificate) {
				return errors.New("invalid TLS certificate identifier")
			}
			if p.Redirect && (p.Certificate == "" || p.Kind != ProxyKindHTTPShared) {
				return errors.New("HTTPS redirect is only supported on shared HTTP proxy rules with a TLS certificate")
			}
		} else {
			if p.Path != "" && p.Path != "/" || p.HostHeader != "" || p.CheckPath != "" || p.Methods != "" || p.Certificate != "" || p.Redirect || p.Limit > 0 {
				return errors.New("HTTP-only policies cannot be set on TCP or TLS-SNI proxy rules")
			}
		}

		host := strings.ToLower(p.Host)
		switch p.Kind {
		case ProxyKindHTTPShared:
			if len(host) == 0 || len(host) > 253 || !domain.MatchString(host) {
				return errors.New("enter a valid inbound hostname for shared HTTP proxy rules")
			}
			if p.ListenPort != 0 || p.ListenAddress != "" {
				return errors.New("shared HTTP proxy rules use the gateway HTTP/HTTPS listener")
			}
			if !p.Disabled {
				hk := host + " " + effectiveProxyPath(p)
				if sharedKeys[hk] {
					return errors.New("duplicate hostname and prefix across routes and shared proxy rules")
				}
				sharedKeys[hk] = true
			}

		case ProxyKindHTTPDedicated:
			if host != "" && (len(host) > 253 || !domain.MatchString(host)) {
				return errors.New("enter a valid hostname or leave blank for catch-all dedicated HTTP proxy")
			}
			if p.Certificate != "" && host == "" {
				return errors.New("dedicated HTTPS proxy rules require an inbound hostname")
			}
			if p.ListenPort < 1 || p.ListenPort > 65535 {
				return errors.New("enter a valid listener port (1–65535)")
			}
			if p.ListenAddress != "" && !isValidHostBindAddr(p.ListenAddress) {
				return errors.New("select 0.0.0.0, 127.0.0.1, or a private IPv4 listener address")
			}
			if !p.Disabled {
				addr := effectiveListenAddress(p, rev)
				if p.ListenPort == ingressPort && addressesOverlap(addr, ingressAddr) {
					return fmt.Errorf("listener %s:%d conflicts with the gateway HTTP port", addr, p.ListenPort)
				}
				if ingressHasHTTPS && rev.HTTPSPort > 0 && p.ListenPort == rev.HTTPSPort && addressesOverlap(addr, ingressAddr) {
					return fmt.Errorf("listener %s:%d conflicts with the gateway HTTPS port", addr, p.ListenPort)
				}
				for _, prev := range claims {
					if prev.port == p.ListenPort && addressesOverlap(prev.addr, addr) {
						if prev.kind != ProxyKindHTTPDedicated || prev.addr != addr {
							return fmt.Errorf("listener %s:%d conflicts with another proxy listener", addr, p.ListenPort)
						}
					}
				}
				claims = append(claims, listenerClaim{kind: p.Kind, addr: addr, port: p.ListenPort})
				dk := fmt.Sprintf("%s:%d|%s|%s", addr, p.ListenPort, host, effectiveProxyPath(p))
				if seenDedicatedHTTP[dk] {
					return errors.New("duplicate dedicated HTTP proxy hostname and prefix on the same listener")
				}
				seenDedicatedHTTP[dk] = true
				certKey := fmt.Sprintf("%s:%d|%s", addr, p.ListenPort, host)
				if prevCert, ok := dedicatedCertByHost[certKey]; ok && prevCert != p.Certificate {
					return errors.New("dedicated HTTP proxy rules on the same listener and hostname must share TLS settings")
				}
				dedicatedCertByHost[certKey] = p.Certificate
				listenerID := fmt.Sprintf("%s:%d", addr, p.ListenPort)
				wantTLS := p.Certificate != ""
				if prevTLS, ok := dedicatedTLSByListener[listenerID]; ok && prevTLS != wantTLS {
					return errors.New("dedicated HTTP proxy rules on the same listener must either all use TLS or all use plain HTTP")
				}
				dedicatedTLSByListener[listenerID] = wantTLS
			}

		case ProxyKindTLSSNI:
			if len(host) == 0 || len(host) > 253 || !domain.MatchString(host) {
				return errors.New("enter a valid TLS SNI hostname (e.g. api.partner.com)")
			}
			if p.ListenPort < 1 || p.ListenPort > 65535 {
				return errors.New("enter a valid TLS-SNI listener port (e.g. 443)")
			}
			if p.ListenAddress != "" && !isValidHostBindAddr(p.ListenAddress) {
				return errors.New("select 0.0.0.0, 127.0.0.1, or a private IPv4 listener address")
			}
			if !p.Disabled {
				addr := effectiveListenAddress(p, rev)
				if p.ListenPort == ingressPort && addressesOverlap(addr, ingressAddr) {
					return fmt.Errorf("listener %s:%d conflicts with the gateway HTTP port", addr, p.ListenPort)
				}
				if ingressHasHTTPS && rev.HTTPSPort > 0 && p.ListenPort == rev.HTTPSPort && addressesOverlap(addr, ingressAddr) {
					return fmt.Errorf("listener %s:%d conflicts with the gateway HTTPS port (set gateway HTTPS port to 0 or pick a separate port)", addr, p.ListenPort)
				}
				for _, prev := range claims {
					if prev.port == p.ListenPort && addressesOverlap(prev.addr, addr) {
						if prev.kind != ProxyKindTLSSNI || prev.addr != addr {
							return fmt.Errorf("listener %s:%d conflicts with another proxy listener", addr, p.ListenPort)
						}
					}
				}
				claims = append(claims, listenerClaim{kind: p.Kind, addr: addr, port: p.ListenPort})
				sk := fmt.Sprintf("%s:%d|%s", addr, p.ListenPort, host)
				if seenSNI[sk] {
					return errors.New("duplicate TLS-SNI hostname on the same listener port")
				}
				seenSNI[sk] = true
			}

		case ProxyKindTCPDedicated:
			if host != "" {
				return errors.New("dedicated TCP port rules do not match HTTP hostnames; use TLS-SNI or HTTP mode for domain matching")
			}
			if p.ListenPort < 1 || p.ListenPort > 65535 {
				return errors.New("enter a valid TCP listener port (1–65535)")
			}
			if p.ListenAddress != "" && !isValidHostBindAddr(p.ListenAddress) {
				return errors.New("select 0.0.0.0, 127.0.0.1, or a private IPv4 listener address")
			}
			if !p.Disabled {
				addr := effectiveListenAddress(p, rev)
				if p.ListenPort == ingressPort && addressesOverlap(addr, ingressAddr) {
					return fmt.Errorf("listener %s:%d conflicts with the gateway HTTP port", addr, p.ListenPort)
				}
				if ingressHasHTTPS && rev.HTTPSPort > 0 && p.ListenPort == rev.HTTPSPort && addressesOverlap(addr, ingressAddr) {
					return fmt.Errorf("listener %s:%d conflicts with the gateway HTTPS port", addr, p.ListenPort)
				}
				for _, prev := range claims {
					if prev.port == p.ListenPort && addressesOverlap(prev.addr, addr) {
						return fmt.Errorf("listener %s:%d is already used by another proxy rule", addr, p.ListenPort)
					}
				}
				claims = append(claims, listenerClaim{kind: p.Kind, addr: addr, port: p.ListenPort})
			}
		}
	}
	return nil
}

func renderExternalDNS(b *strings.Builder, rev Revision) error {
	servers, err := parseDNSServers(rev.DNSServers)
	if err != nil {
		return err
	}
	b.WriteString("resolvers external_dns\n")
	if len(servers) == 0 {
		b.WriteString("  parse-resolv-conf\n")
	} else {
		for i, srv := range servers {
			fmt.Fprintf(b, "  nameserver dns%d %s\n", i+1, srv)
		}
	}
	b.WriteString(`  resolve_retries 3
  timeout resolve 1s
  timeout retry 1s
  hold valid 10s
  hold nx 5s
  accepted_payload_size 8192
`)
	return nil
}

func renderProxyServerLine(b *strings.Builder, index int, t ProxyTarget, isPassthrough bool) {
	addr := canonicalTargetAddress(t.Address)
	hostPort := net.JoinHostPort(addr, strconv.Itoa(t.Port))
	weight := t.Weight
	if weight <= 0 {
		weight = 100
	}
	fmt.Fprintf(b, "  server node%d %s weight %d", index+1, hostPort, weight)
	if t.Backup {
		b.WriteString(" backup")
	}
	if t.Check {
		b.WriteString(" check inter 3s fall 2 rise 1")
	}
	if !isPassthrough && t.SSL {
		verify := t.Verify
		if verify == "" {
			verify = "none"
		}
		sni := strings.ToLower(strings.TrimSpace(t.SNI))
		if sni == "" && !isIPLiteral(addr) {
			sni = addr
		}
		if verify == "required" {
			b.WriteString(" ssl verify required ca-file /etc/ssl/certs/ca-certificates.crt")
			if sni != "" {
				fmt.Fprintf(b, " verifyhost %s", sni)
			}
		} else {
			b.WriteString(" ssl verify none")
		}
		if sni != "" {
			fmt.Fprintf(b, " sni str(%s)", sni)
			if t.Check {
				fmt.Fprintf(b, " check-sni %s", sni)
			}
		}
	}
	if !isIPLiteral(addr) {
		b.WriteString(" resolvers external_dns resolve-prefer ipv4 init-addr last,libc,none")
	}
	b.WriteByte('\n')
}

func proxyCheckHost(p ProxyRoute) string {
	if p.HostHeader != "" {
		return p.HostHeader
	}
	uniform := ""
	for _, t := range p.Targets {
		candidate := strings.ToLower(strings.TrimSpace(t.SNI))
		if candidate == "" {
			addr := canonicalTargetAddress(t.Address)
			if !isIPLiteral(addr) {
				candidate = addr
			}
		}
		if candidate == "" {
			uniform = ""
			break
		}
		if uniform == "" {
			uniform = candidate
		} else if uniform != candidate {
			uniform = ""
			break
		}
	}
	if uniform != "" {
		return uniform
	}
	return strings.ToLower(p.Host)
}

func renderProxyBackend(b *strings.Builder, p ProxyRoute) {
	name := proxyBackend(p)
	isHTTP := p.Kind == ProxyKindHTTPShared || p.Kind == ProxyKindHTTPDedicated
	mode := "tcp"
	if isHTTP {
		mode = "http"
	}
	fmt.Fprintf(b, "backend %s\n  mode %s\n  balance %s\n  timeout connect %ds\n  timeout server %ds\n",
		name, mode, effectiveProxyBalance(p), effectiveProxyConnectTimeout(p), effectiveProxyTimeout(p))

	targetLabel := proxyKey(p)
	if len(p.Targets) > 0 {
		targetLabel = net.JoinHostPort(canonicalTargetAddress(p.Targets[0].Address), strconv.Itoa(p.Targets[0].Port))
	}

	if isHTTP {
		if p.AccessLog {
			fmt.Fprintf(b, "  http-request set-log-level info\n  http-request set-var(txn.target) str(%s)\n", targetLabel)
		}
		for _, rule := range []struct{ value, expr string }{
			{p.Deny, "if { src"},
			{p.Allow, "unless { src"},
			{p.Methods, "unless { method"},
		} {
			if fields := list(rule.value); len(fields) > 0 {
				fmt.Fprintf(b, "  http-request deny %s %s }\n", rule.expr, strings.Join(fields, " "))
			}
		}
		if p.Limit > 0 {
			win := effectiveProxyWindow(p)
			fmt.Fprintf(b, "  stick-table type ip size 10k expire %ds store http_req_rate(%ds)\n  http-request track-sc0 src\n  http-request deny deny_status 429 if { sc_http_req_rate(0) gt %d }\n", win, win, p.Limit)
		}
		if p.HostHeader != "" {
			fmt.Fprintf(b, "  http-request set-header Host %s\n", p.HostHeader)
		}
		if p.CheckPath != "" {
			if host := proxyCheckHost(p); host != "" {
				fmt.Fprintf(b, "  option httpchk\n  http-check send meth GET uri %s ver HTTP/1.1 hdr Host %s\n", p.CheckPath, host)
			} else {
				fmt.Fprintf(b, "  option httpchk GET %s\n", p.CheckPath)
			}
		}
	} else {
		if p.AccessLog {
			fmt.Fprintf(b, "  tcp-request content set-log-level info\n  tcp-request content set-var(sess.target) str(%s)\n", targetLabel)
			if p.Kind == ProxyKindTLSSNI {
				fmt.Fprintf(b, "  tcp-request content set-var(sess.sni) str(%s)\n", strings.ToLower(p.Host))
			}
		}
		if fields := list(p.Deny); len(fields) > 0 {
			fmt.Fprintf(b, "  tcp-request content reject if { src %s }\n", strings.Join(fields, " "))
		}
		if fields := list(p.Allow); len(fields) > 0 {
			fmt.Fprintf(b, "  tcp-request content reject unless { src %s }\n", strings.Join(fields, " "))
		}
	}

	for i, t := range p.Targets {
		renderProxyServerLine(b, i, t, p.Kind == ProxyKindTLSSNI)
	}
}

func renderDedicatedProxySections(b *strings.Builder, rev Revision) {
	type listenerKey struct {
		kind string
		addr string
		port int
	}
	groups := map[listenerKey][]ProxyRoute{}
	var keys []listenerKey
	hasSNI := false
	for _, p := range rev.Proxies {
		if p.Disabled || p.Kind == ProxyKindHTTPShared {
			continue
		}
		if p.Kind == ProxyKindTLSSNI {
			hasSNI = true
		}
		k := listenerKey{kind: p.Kind, addr: effectiveListenAddress(p, rev), port: p.ListenPort}
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], p)
	}
	slices.SortFunc(keys, func(a, c listenerKey) int {
		if a.port != c.port {
			return a.port - c.port
		}
		if a.addr != c.addr {
			return strings.Compare(a.addr, c.addr)
		}
		return strings.Compare(a.kind, c.kind)
	})

	for _, k := range keys {
		items := groups[k]
		feName := proxyFrontendName(k.kind, k.addr, k.port)
		switch k.kind {
		case ProxyKindHTTPDedicated:
			slices.SortStableFunc(items, func(a, c ProxyRoute) int {
				// Specific hosts before catch-all, longer paths before shorter paths.
				if (a.Host == "") != (c.Host == "") {
					if a.Host == "" {
						return 1
					}
					return -1
				}
				return len(effectiveProxyPath(c)) - len(effectiveProxyPath(a))
			})
			var certIDs []string
			hasLog := false
			maxTimeout := 60
			for _, p := range items {
				if p.Certificate != "" && !slices.Contains(certIDs, p.Certificate) {
					certIDs = append(certIDs, p.Certificate)
				}
				if p.AccessLog {
					hasLog = true
				}
				if t := effectiveProxyTimeout(p); t > maxTimeout {
					maxTimeout = t
				}
			}
			slices.Sort(certIDs)
			fmt.Fprintf(b, "frontend %s\n  mode http\n", feName)
			if len(certIDs) > 0 {
				var certArgs strings.Builder
				for _, cid := range certIDs {
					fmt.Fprintf(&certArgs, " crt /conf/ssl/%s.pem", cid)
				}
				fmt.Fprintf(b, "  bind %s:%d ssl%s strict-sni ssl-min-ver TLSv1.2\n", k.addr, k.port, certArgs.String())
			} else {
				fmt.Fprintf(b, "  bind %s:%d\n", k.addr, k.port)
			}
			if maxTimeout > 60 {
				fmt.Fprintf(b, "  timeout client %ds\n", maxTimeout)
			}
			guarded := rev.GuardPaths && slices.ContainsFunc(items, func(p ProxyRoute) bool { return effectiveProxyPath(p) != "/" })
			if guarded {
				b.WriteString(pathNormalizers)
			}
			if hasLog {
				b.WriteString(accessLogFormat)
			}
			defaultBe := "unmatched"
			for _, p := range items {
				be := proxyBackend(p)
				host := strings.ToLower(p.Host)
				path := effectiveProxyPath(p)
				if host == "" && path == "/" {
					defaultBe = be
					continue
				}
				if host != "" {
					fmt.Fprintf(b, "  acl h_%s hdr(host),field(1,:) -i %s\n", be, host)
				}
				if path != "/" {
					fmt.Fprintf(b, "  acl p_%[1]s path %[2]s\n  acl p_%[1]s path_beg %[2]s/\n", be, path)
				}
			}
			if guarded {
				var guard pathGuard
				for _, p := range items {
					guard.add(p.Host, proxyBackend(p), effectiveProxyPath(p), p.restricted())
				}
				guard.write(b)
			}
			if len(certIDs) > 0 {
				for _, p := range items {
					host := strings.ToLower(p.Host)
					if host != "" {
						fmt.Fprintf(b, "  http-request deny deny_status 403 if h_%s { ssl_fc } !{ ssl_fc_sni -i %s }\n", proxyBackend(p), host)
					}
				}
			}
			for _, p := range items {
				be := proxyBackend(p)
				host := strings.ToLower(p.Host)
				path := effectiveProxyPath(p)
				if host == "" && path == "/" {
					continue
				}
				var conds []string
				if host != "" {
					conds = append(conds, "h_"+be)
				}
				if path != "/" {
					conds = append(conds, "p_"+be)
				}
				fmt.Fprintf(b, "  use_backend %s if %s\n", be, strings.Join(conds, " "))
			}
			fmt.Fprintf(b, "  default_backend %s\n", defaultBe)
			for _, p := range items {
				renderProxyBackend(b, p)
			}

		case ProxyKindTLSSNI:
			maxTimeout := 60
			hasLog := false
			for _, p := range items {
				if t := effectiveProxyTimeout(p); t > maxTimeout {
					maxTimeout = t
				}
				if p.AccessLog {
					hasLog = true
				}
			}
			fmt.Fprintf(b, "frontend %s\n  mode tcp\n  bind %s:%d\n  timeout client %ds\n", feName, k.addr, k.port, maxTimeout)
			if hasLog {
				b.WriteString(tcpAccessLogFormat)
			}
			b.WriteString("  tcp-request inspect-delay 5s\n  tcp-request content accept if { req.ssl_hello_type 1 }\n  tcp-request content reject if { req.len gt 0 } !{ req.ssl_hello_type 1 }\n")
			for _, p := range items {
				fmt.Fprintf(b, "  use_backend %s if { req.ssl_sni -i %s }\n", proxyBackend(p), strings.ToLower(p.Host))
			}
			b.WriteString("  default_backend unmatched_tcp\n")
			for _, p := range items {
				renderProxyBackend(b, p)
			}

		case ProxyKindTCPDedicated:
			p := items[0]
			clientTimeout := 60
			if t := effectiveProxyTimeout(p); t > clientTimeout {
				clientTimeout = t
			}
			fmt.Fprintf(b, "frontend %s\n  mode tcp\n  bind %s:%d\n  timeout client %ds\n", feName, k.addr, k.port, clientTimeout)
			if p.AccessLog {
				b.WriteString(tcpAccessLogFormat)
			}
			fmt.Fprintf(b, "  default_backend %s\n", proxyBackend(p))
			renderProxyBackend(b, p)
		}
	}
	if hasSNI {
		b.WriteString("backend unmatched_tcp\n  mode tcp\n  tcp-request content reject\n")
	}
}
