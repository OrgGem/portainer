package traffic

import (
	"fmt"
	"slices"
	"strings"
)

// Path prefix rules hold only if HAProxy matches the same path the application
// serves. Rewrite the equivalent spellings of a path before any rule reads it.
const pathNormalizers = `  http-request normalize-uri percent-decode-unreserved
  http-request normalize-uri path-merge-slashes
  http-request normalize-uri path-strip-dot
  http-request normalize-uri path-strip-dotdot full
`

// Some applications also read these as separators (encoded slash, backslash,
// path parameters). They cannot be rewritten safely, so refuse them.
const unsafePathACL = `  acl unsafe_path path -m sub -i %2f %5c ;
  acl unsafe_path path -m sub \\
`

// guardsPaths reports whether an active HTTP rule selects by path prefix.
// Revisions applied before GuardPaths render unchanged, so that an upgrade does
// not report drift on a running gateway.
func guardsPaths(rev Revision) bool {
	return rev.GuardPaths && (slices.ContainsFunc(rev.Routes, func(r Route) bool { return !r.Disabled && r.Path != "/" }) ||
		slices.ContainsFunc(rev.Proxies, func(p ProxyRoute) bool {
			return !p.Disabled && (p.Kind == ProxyKindHTTPShared || p.Kind == ProxyKindHTTPDedicated) && effectiveProxyPath(p) != "/"
		}))
}

// pathGuard collects the hostnames of one frontend which select by path.
type pathGuard struct {
	hosts map[string]bool
	rules strings.Builder
}

// add guards the path prefix of the rule named name, whose h_<name> and p_<name>
// ACLs are already declared. An empty host is a rule for every hostname.
//
// A restricted rule also refuses other letter cases of its prefix: they miss
// the rule, yet a case-insensitive application serves them the same page.
func (g *pathGuard) add(host, name, path string, restricted bool) {
	if path == "/" {
		return
	}
	cond := ""
	if host != "" {
		cond = "h_" + name + " "
	}
	host = strings.ToLower(host)
	if !g.hosts[host] {
		if g.hosts == nil {
			g.hosts = map[string]bool{}
		}
		g.hosts[host] = true
		fmt.Fprintf(&g.rules, "  http-request deny deny_status 400 if %sunsafe_path\n", cond)
	}
	if restricted {
		fmt.Fprintf(&g.rules, "  acl i_%[1]s path -i %[2]s\n  acl i_%[1]s path_beg -i %[2]s/\n", name, path)
		fmt.Fprintf(&g.rules, "  http-request deny deny_status 404 if %[1]si_%[2]s !p_%[2]s\n", cond, name)
	}
}

func (r Route) restricted() bool {
	return r.Allow != "" || r.Deny != "" || r.Methods != "" || r.Header != "" || r.Limit > 0
}

func (p ProxyRoute) restricted() bool {
	return p.Allow != "" || p.Deny != "" || p.Methods != "" || p.Limit > 0
}

func (g *pathGuard) write(b *strings.Builder) {
	if len(g.hosts) > 0 {
		b.WriteString(unsafePathACL + g.rules.String())
	}
}
