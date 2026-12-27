package security

import (
	"net/http"
	"strconv"
	"strings"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/authorization"
)

// Endpoint routes are deny by default. Metrics readers perform a second,
// resource-specific check through the same authenticated Docker proxy.
func CheckAccessEndpointFeature(r *http.Request, a *authorization.StandaloneAccess) bool {
	if r.Method != http.MethodGet || a == nil || a.Domain == nil {
		return false
	}
	path := strings.TrimPrefix(r.URL.Path, "/api")
	for _, ep := range a.Domain.Endpoints {
		prefix := "/endpoints/" + strconv.Itoa(int(ep))
		if path == prefix {
			return a.AllowsFeature("environment.view")
		}
		if !strings.HasPrefix(path, prefix+"/") {
			continue
		}
		tail := strings.TrimPrefix(path, prefix+"/")
		if tail == "metrics" {
			return a.AllowsFeature("metrics.view")
		}
		if tail == "monitoring/metrics" || tail == "containers/metrics" || (strings.HasPrefix(tail, "containers/") && strings.HasSuffix(tail, "/metrics") && strings.Count(tail, "/") == 2) {
			return a.AllowsFeature("metrics.view") && a.AllowsFeature("containers.view")
		}
	}
	return false
}

func (ctx *RestrictedRequestContext) customEndpoint(ep *p.Endpoint) (allowed, enforced bool) {
	if ctx.accessStore == nil || !authorization.SupportsStandaloneRoles(ep) {
		return false, false
	}
	d, enforced, err := authorization.CheckAccess(ctx.accessStore, ctx.UserID, ep.ID, "environment.view", p.AccessResource{})
	if err != nil {
		return false, true
	}
	return d.Status == "allowed", enforced
}
