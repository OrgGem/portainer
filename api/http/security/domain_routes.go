package security

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/portainer/portainer/pkg/libhttp/request"
)

// Only the internal metrics reader can request this projection. An HTTP
// client asking for raw Docker inspect must still hold containers.inspect.
type metricsInspectKey struct{}

func WithMetricsInspect(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), metricsInspectKey{}, true))
}

// DockerAccessAction is the allowlist shared by both proxy stages. An action
// admits the operation to the resource check; it never authorizes a resource.
func DockerAccessAction(r *http.Request, path string) string {
	if r.Header.Get("Upgrade") != "" || request.ContainsEncodedSeparator(r.URL.EscapedPath()) {
		return ""
	}
	get := r.Method == http.MethodGet
	switch path {
	case "/_ping", "/ping", "/version", "/info":
		if get || r.Method == http.MethodHead {
			return "environment.view"
		}
	case "/host/metrics":
		if get {
			return "metrics.view"
		}
	case "/containers/json":
		if get {
			return "containers.view"
		}
	case "/volumes":
		if get {
			return "volumes.view"
		}
	case "/networks":
		if get {
			return "networks.view"
		}
	case "/images/json":
		if get {
			return "images.view"
		}
	case "/images/create":
		if r.Method == http.MethodPost && r.URL.Query().Get("fromImage") != "" && !r.URL.Query().Has("fromSrc") {
			return "images.pull"
		}
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) < 2 || len(parts) > 3 || parts[1] == "" || parts[1] == "." || parts[1] == ".." || strings.ContainsAny(parts[1], "\\\x00%") {
		return ""
	}
	if len(parts) == 2 {
		// The proxy dispatches these reserved paths before its per-resource
		// branch. Never reinterpret them as names with a different method.
		if parts[1] == "create" || parts[1] == "prune" || parts[1] == "json" {
			return ""
		}
		switch parts[0] {
		case "containers":
			if r.Method == http.MethodDelete {
				return "containers.delete"
			}
		case "volumes", "networks":
			if get {
				return parts[0] + ".view"
			}
			if r.Method == http.MethodDelete {
				return parts[0] + ".delete"
			}
		case "images":
			if r.Method == http.MethodDelete {
				return "images.delete"
			}
		}
		return ""
	}
	op := parts[2]
	switch parts[0] {
	case "containers":
		if get {
			switch op {
			case "json":
				if r.Context().Value(metricsInspectKey{}) == true {
					return "metrics.view"
				}
				return "containers.inspect"
			case "top", "changes":
				return "containers.inspect"
			case "logs":
				return "containers.logs"
			case "stats":
				return "metrics.view"
			}
		} else if r.Method == http.MethodPost {
			switch op {
			case "start", "stop", "restart", "kill":
				if op != "kill" && r.URL.Query().Has("signal") {
					return ""
				}
				if op == "start" && r.ContentLength != 0 {
					return ""
				}
				return "containers." + op
			case "pause", "unpause":
				return "containers.pause"
			case "exec", "resize":
				return "containers.exec"
			}
		}
	case "exec":
		if (get && op == "json") || (r.Method == http.MethodPost && op == "resize") {
			return "containers.exec"
		}
	case "images":
		if get && (op == "json" || op == "history") {
			return "images.view"
		}
	case "v2":
		if parts[1] != "browse" || !standaloneVolumeBrowse(p.StandaloneEnvironmentAdmin, r, path) {
			return ""
		}
		switch op {
		case "ls":
			return "volumes.browse"
		case "text":
			if get {
				return "volumes.download"
			}
			return "volumes.edit"
		case "get":
			return "volumes.download"
		case "put":
			return "volumes.upload"
		case "mkdir":
			return "volumes.mkdir"
		case "rename":
			return "volumes.rename"
		case "delete":
			return "volumes.deleteFile"
		}
	}
	return ""
}

func StackTarget(stack *p.Stack) p.AccessResource {
	return p.AccessResource{Kind: "stack", ID: strconv.Itoa(int(stack.ID)), EndpointID: stack.EndpointID}
}

// Stack writes are intentionally enumerated. In particular PUT /stacks/{id}
// changes the compose document AND deploys it, while DELETE is independent.
func allowsStackRoute(r *http.Request, path string, access *authorization.StandaloneAccess, ep p.EndpointID) bool {
	parts := strings.Split(strings.TrimPrefix(path, "/stacks/"), "/")
	if len(parts) == 0 {
		return false
	}
	if parts[0] == "create" {
		return r.Method == http.MethodPost && len(parts) == 3 && parts[1] == "standalone" &&
			(parts[2] == "file" || parts[2] == "string") && access.CustomRole.Scope == "all" &&
			access.AllowsFeature("stacks.create") && access.AllowsFeature("stacks.deploy")
	}
	if path == "/stacks/log-mappings/archive" {
		return r.Method == http.MethodPost && access.AllowsFeature("archive.search")
	}
	if parts[0] == "log-mappings" && len(parts) == 1 {
		return r.Method == http.MethodGet && access.AllowsFeature("vector.view")
	}
	if path == "/stacks/vault/mappings" {
		return r.Method == http.MethodGet && access.AllowsFeature("vault.view")
	}
	id, err := strconv.Atoi(parts[0])
	if err != nil || id <= 0 || strconv.Itoa(id) != parts[0] {
		return false
	}
	target := p.AccessResource{Kind: "stack", ID: parts[0], EndpointID: ep}
	allows := func(action string) bool { return access.Allows(action, target) }
	if !allows("stacks.view") {
		return false
	}
	switch r.Method + " " + strings.Join(parts[1:], "/") {
	case "GET ", "GET controls", "GET deployments":
		return true
	case "GET file":
		return allows("config.view") || allows("stacks.edit")
	case "GET git/deployments":
		return allows("git.history")
	case "GET vault", "GET vault/template":
		return allows("vault.view")
	case "GET traffic-proposals":
		return allows("traffic.view")
	case "POST traffic-proposals":
		return allows("traffic.propose")
	case "PUT ":
		return allows("stacks.edit") && allows("stacks.deploy")
	case "DELETE ":
		return !strings.EqualFold(r.URL.Query().Get("external"), "true") && allows("stacks.delete")
	case "POST start", "POST stop":
		return allows("stacks." + parts[1])
	case "POST redeploy":
		return allows("stacks.deploy")
	case "PUT git/redeploy":
		return allows("git.deploy") && allows("stacks.deploy")
	case "POST configurations":
		return allows("config.upload")
	}
	if len(parts) == 4 && parts[1] == "configurations" && parts[2] != "" {
		switch r.Method + " " + parts[3] {
		case "POST apply", "POST rollback":
			return allows("config." + parts[3])
		case "GET content":
			return allows("config.view")
		}
	}
	return false
}

func allowsDomainRequest(r *http.Request, access *authorization.StandaloneAccess, ep p.EndpointID, dockerProxy bool) bool {
	if access.CustomRole == nil || !access.AllowsFeature("environment.view") || request.ContainsEncodedSeparator(r.URL.EscapedPath()) {
		return false
	}
	path := r.URL.Path
	if !dockerProxy {
		path = strings.TrimPrefix(path, "/api")
		if prefix := standaloneDockerPrefix.FindStringIndex(path); prefix != nil {
			path = "/" + path[prefix[1]:]
			dockerProxy = true
		}
	}
	if dockerProxy {
		path = request.TrimDockerVersion(path)
		action := DockerAccessAction(r, path)
		if action == "" || !access.AllowsFeature(action) {
			return false
		}
		if strings.HasPrefix(path, "/containers/") && !access.AllowsFeature("containers.view") {
			return false
		}
		if action == "images.pull" && access.CustomRole.Scope != "all" {
			return false
		}
		return true
	}
	if strings.HasPrefix(path, "/stacks/") {
		return allowsStackRoute(r, path, access, ep)
	}
	if path == "/websocket/attach" || path == "/websocket/exec" {
		return r.Method == http.MethodGet && access.AllowsFeature("containers.exec")
	}
	if strings.HasPrefix(path, "/docker/") {
		if strings.HasPrefix(path, "/docker/"+strconv.Itoa(int(ep))+"/containers/") && strings.HasSuffix(path, "/gpus") && strings.Count(path, "/") == 5 {
			return r.Method == http.MethodGet && access.AllowsFeature("containers.inspect")
		}
		if strings.HasPrefix(path, "/docker/"+strconv.Itoa(int(ep))+"/containers/") && strings.HasSuffix(path, "/logs") && strings.Count(path, "/") == 5 {
			return r.Method == http.MethodGet && access.AllowsFeature("containers.logs")
		}
		switch path {
		case "/docker/" + strconv.Itoa(int(ep)) + "/dashboard":
			return r.Method == http.MethodGet
		case "/docker/" + strconv.Itoa(int(ep)) + "/images":
			return r.Method == http.MethodGet && access.AllowsFeature("images.view")
		}
		return false
	}
	return CheckAccessEndpointFeature(r, access)
}
