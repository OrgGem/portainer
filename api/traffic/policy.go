package traffic

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Log only the path (no query), method, direct peer and fixed route identity.
// Control-plane and unmatched requests never inherit a backend's log opt-in.
const accessLogFormat = `  log stdout format raw local0
  log-format '{"client_ip":"%ci","method":"%[var(txn.verb),json(utf8s)]","path":"%[var(txn.uri),json(utf8s)]","status":%ST,"bytes":%B,"duration_ms":%Ta,"target":"%[var(txn.target),json(utf8s)]","backend":"%b"}'
  http-request set-log-level silent
  http-request set-var(txn.verb) method
  http-request set-var(txn.uri) path
`

var certID = regexp.MustCompile(`^[0-9a-f]{64}$`)
var headerValue = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,100}$`)

func validatePolicy(r Route) error {
	if r.Certificate != "" && !certID.MatchString(r.Certificate) || r.Redirect && r.Certificate == "" {
		return errors.New("select a certificate for HTTPS redirects")
	}
	if r.Header != "" || r.HeaderValue != "" {
		if !slices.Contains([]string{"X-Environment", "X-API-Version", "X-Region", "Content-Type"}, r.Header) || !headerValue.MatchString(r.HeaderValue) {
			return errors.New("select an allowed header and a single literal value")
		}
	}
	if r.Canary != "" {
		if !sourcePattern.MatchString(r.Canary) || stackPart(r.Canary) != stackPart(r.Source) || r.Source == r.Canary || r.CanaryPort < 1 || r.CanaryPort > 65535 || r.CanaryPercent < 0 || r.CanaryPercent > 100 {
			return errors.New("select a different service in the same stack, a valid port and 0–100 percent")
		}
	} else if r.CanaryPercent != 0 || r.CanaryPort != 0 {
		return errors.New("select a canary service first")
	}
	return nil
}

func stackPart(source string) string {
	i := strings.LastIndexByte(source, '/')
	if i < 0 {
		return ""
	}
	return source[:i]
}

func tlsBindings(rev Revision) (string, error) {
	type tlsRule struct {
		cert     string
		redirect bool
	}
	hosts := map[string]tlsRule{}
	var ids []string
	check := func(host, cert string, redirect bool) error {
		host = strings.ToLower(host)
		if other, ok := hosts[host]; ok && (other.cert != cert || other.redirect != redirect) {
			return errors.New("all routes on a hostname must share the same TLS and redirect settings")
		}
		hosts[host] = tlsRule{cert: cert, redirect: redirect}
		if cert == "" {
			return nil
		}
		if rev.HTTPSPort < 1 || rev.HTTPSPort > 65535 {
			return errors.New("configure the gateway HTTPS port first")
		}
		if !slices.Contains(ids, cert) {
			ids = append(ids, cert)
		}
		return nil
	}
	for _, r := range rev.Routes {
		if r.Disabled {
			continue
		}
		if err := check(r.Host, r.Certificate, r.Redirect); err != nil {
			return "", err
		}
	}
	for _, p := range rev.Proxies {
		if p.Disabled || p.Kind != ProxyKindHTTPShared {
			continue
		}
		if err := check(p.Host, p.Certificate, p.Redirect); err != nil {
			return "", err
		}
	}
	slices.Sort(ids)
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, " crt /conf/ssl/%s.pem", id)
	}
	return b.String(), nil
}
