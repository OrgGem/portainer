// Package traffic owns the configuration for a single standalone Docker gateway.
package traffic

import (
	"crypto/sha256"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

type Route struct {
	Certificate, Header, HeaderValue, Canary                 string
	CanaryPort, CanaryPercent                                int
	Redirect, AccessLog, Maintenance                         bool
	Source, Host, Path, Balance, Check, Methods, Allow, Deny string
	Port, Limit, Window, Timeout                             int
	Disabled                                                 bool
}

type Source struct {
	ID, Stack, Service, Network, Alias, NetworkID, Compose, Commit string
	StackID, Replicas                                              int
	Published, Ready                                               bool
}

type Revision struct {
	HTTPSPort   int
	Deployments map[string]string
	ProposalID  string
	Number      int
	Marker      string
	Hash        string
	Routes      []Route
	Actor       int
	Created     int64
}

var domain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
var pathPattern = regexp.MustCompile(`^/[a-zA-Z0-9/_~.-]{0,240}$`)
var methodPattern = regexp.MustCompile(`^(GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS)$`)
var sourcePattern = regexp.MustCompile(`^[0-9]+/[0-9]+/[A-Za-z0-9._-]+$`)
var markerPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

func alias(source string) string { return fmt.Sprintf("pt-%x", sha256.Sum256([]byte(source)))[:23] }
func backend(r Route) string {
	return fmt.Sprintf("be_%x", sha256.Sum256([]byte(r.Host+" "+r.Path)))[:19]
}

func list(value string) []string { return strings.Fields(strings.ReplaceAll(value, ",", " ")) }
func validate(routes []Route) error {
	if len(routes) > 32 {
		return fmt.Errorf("maximum 32 routes per gateway")
	}
	seen := map[string]bool{}
	for _, r := range routes {
		if err := validatePolicy(r); err != nil {
			return err
		}
		if !sourcePattern.MatchString(r.Source) || len(r.Host) > 253 || !domain.MatchString(r.Host) || !pathPattern.MatchString(r.Path) || r.Check != "" && !pathPattern.MatchString(r.Check) || r.Port < 1 || r.Port > 65535 || r.Timeout < 1 || r.Timeout > 300 || r.Limit < 0 || r.Limit > 1000000 || r.Window < 1 || r.Window > 3600 || r.Balance != "roundrobin" && r.Balance != "leastconn" {
			return fmt.Errorf("invalid route, hostname, path, port or policy")
		}
		if len(r.Path) > 1 && strings.HasSuffix(r.Path, "/") {
			return fmt.Errorf("remove trailing slash from prefix")
		}
		for _, v := range list(r.Methods) {
			if !methodPattern.MatchString(v) {
				return fmt.Errorf("unsupported method")
			}
		}
		for _, v := range append(list(r.Allow), list(r.Deny)...) {
			if _, err := netip.ParsePrefix(v); err != nil {
				return fmt.Errorf("use CIDR notation for address policies")
			}
		}
		if !r.Disabled && seen[backend(r)] {
			return fmt.Errorf("duplicate hostname and prefix")
		}
		if !r.Disabled {
			seen[backend(r)] = true
		}
	}
	return nil
}

func Render(rev Revision) (string, error) {
	if !markerPattern.MatchString(rev.Marker) {
		return "", fmt.Errorf("invalid revision marker")
	}
	if err := validate(rev.Routes); err != nil {
		return "", err
	}
	var b strings.Builder
	certs, err := tlsBindings(rev)
	if err != nil {
		return "", err
	}
	logging := slices.ContainsFunc(rev.Routes, func(r Route) bool { return !r.Disabled && r.AccessLog })
	fmt.Fprintf(&b, `global
  stats socket /bridge/stats.sock level user
  maxconn 4096
defaults
  mode http
  timeout connect 5s
  timeout client 60s
  timeout server 30s
resolvers docker_dns
  nameserver local 127.0.0.11:53
  resolve_retries 3
  timeout resolve 1s
  timeout retry 1s
  hold valid 3s
  hold nx 2s
frontend revision
  bind /bridge/revision.sock
  http-request return status 200 content-type text/plain string %s
frontend ingress
  bind :8080
`, rev.Marker)
	if certs != "" {
		fmt.Fprintf(&b, "  bind :8443 ssl%s strict-sni ssl-min-ver TLSv1.2\n", certs)
	}
	if logging {
		b.WriteString(accessLogFormat)
	}
	split := slices.ContainsFunc(rev.Routes, func(r Route) bool { return !r.Disabled && r.Canary != "" })
	legacy := !split && certs == ""
	routes := slices.Clone(rev.Routes)
	slices.SortStableFunc(routes, func(a, c Route) int { return len(c.Path) - len(a.Path) })
	for _, r := range routes {
		if r.Disabled {
			continue
		}
		name := backend(r)
		fmt.Fprintf(&b, "  acl h_%s hdr(host),field(1,:) -i %s\n", name, r.Host)
		if r.Path != "/" {
			fmt.Fprintf(&b, "  acl p_%[1]s path %[2]s\n  acl p_%[1]s path_beg %[2]s/\n", name, r.Path)
		}
		if legacy {
			cond := "h_" + name
			if r.Path != "/" {
				cond += " p_" + name
			}
			fmt.Fprintf(&b, "  use_backend %s if %s\n", name, cond)
		}
	}
	if certs != "" {
		for _, r := range routes {
			if r.Disabled {
				continue
			}
			name := backend(r)
			if r.Certificate != "" {
				fmt.Fprintf(&b, "  http-request deny deny_status 403 if h_%s { ssl_fc } !{ ssl_fc_sni -i %s }\n", name, r.Host)
				if r.Redirect {
					fmt.Fprintf(&b, "  http-request redirect location https://%s:%d%%[pathq] code 308 if h_%s !{ ssl_fc }\n", r.Host, rev.HTTPSPort, name)
				}
			} else {
				fmt.Fprintf(&b, "  http-request deny deny_status 403 if h_%s { ssl_fc }\n", name)
			}
		}
	}
	if split {
		b.WriteString("  http-request set-var(txn.bucket) rand(100)\n")
	}
	for _, r := range routes {
		if legacy || r.Disabled {
			continue
		}
		name := backend(r)
		cond := "h_" + name
		if r.Path != "/" {
			cond += " p_" + name
		}
		if r.Canary != "" && r.CanaryPercent > 0 {
			fmt.Fprintf(&b, "  use_backend %s_next if %s { var(txn.bucket) -m int lt %d }\n", name, cond, r.CanaryPercent)
		}
		fmt.Fprintf(&b, "  use_backend %s if %s\n", name, cond)
	}
	b.WriteString("  default_backend unmatched\nbackend unmatched\n  http-request return status 404\n")
	for _, r := range routes {
		if r.Disabled {
			continue
		}
		renderBackend(&b, r, false)
		if r.Canary != "" {
			renderBackend(&b, r, true)
		}
	}
	if b.Len() > 52000 {
		return "", fmt.Errorf("gateway configuration too large")
	}
	return b.String(), nil
}

func renderBackend(b *strings.Builder, r Route, next bool) {
	name, source, port := backend(r), r.Source, r.Port
	if next {
		name += "_next"
		source = r.Canary
		port = r.CanaryPort
	}
	fmt.Fprintf(b, "backend %s\n  balance %s\n  timeout server %ds\n", name, r.Balance, r.Timeout)
	if r.AccessLog {
		fmt.Fprintf(b, "  http-request set-log-level info\n  http-request set-var(txn.target) str(%s)\n", source)
	}
	if r.Maintenance {
		b.WriteString("  http-request return status 503\n")
	}
	if r.Header != "" {
		fmt.Fprintf(b, "  http-request deny unless { req.hdr(%s) -m str %s }\n", r.Header, r.HeaderValue)
	}
	for _, rule := range []struct{ value, expr string }{{r.Deny, "if { src"}, {r.Allow, "unless { src"}, {r.Methods, "unless { method"}} {
		if fields := list(rule.value); len(fields) > 0 {
			fmt.Fprintf(b, "  http-request deny %s %s }\n", rule.expr, strings.Join(fields, " "))
		}
	}
	if r.Limit > 0 {
		if next {
			fmt.Fprintf(b, "  http-request track-sc0 src table %s\n", backend(r))
		} else {
			fmt.Fprintf(b, "  stick-table type ip size 10k expire %ds store http_req_rate(%ds)\n  http-request track-sc0 src\n", r.Window, r.Window)
		}
		fmt.Fprintf(b, "  http-request deny deny_status 429 if { sc_http_req_rate(0) gt %d }\n", r.Limit)
	}
	if r.Check != "" {
		fmt.Fprintf(b, "  option httpchk GET %s\n", r.Check)
	}
	fmt.Fprintf(b, "  server-template node 16 %s:%d check inter 3s fall 2 rise 1 resolvers docker_dns init-addr none\n", alias(source), port)
}
