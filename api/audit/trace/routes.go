package trace

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/portainer/portainer/api/audit"
)

// Never construct actions from raw paths, URLs, query or body fields. Several
// of these routes carry credentials in exactly those places.
func classify(r *http.Request) (e audit.Event) {
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	write := true
	verb := ""
	switch r.Method {
	case http.MethodPost:
		verb = "create"
	case http.MethodPut, http.MethodPatch:
		verb = "update"
	case http.MethodDelete:
		verb = "delete"
	case http.MethodGet:
		write = false
		if !strings.HasPrefix(path, "websocket/") && !audit.EnabledFor("read") {
			return
		}
	default:
		return
	}
	if len(path) > 2048 {
		return
	}
	p := strings.SplitN(strings.Trim(path, "/"), "/", 10)
	part := func(i int) string {
		if i >= len(p) {
			return ""
		}
		return p[i]
	}
	id := number(part(1))
	set := func(category, kind, action string) {
		e.Category, e.TargetType, e.Action = category, kind, kind+"."+action
		if id > 0 {
			e.TargetID = strconv.Itoa(id)
		}
	}
	switch part(0) {
	case "websocket":
		switch part(1) {
		case "exec":
			set("container", "container", "exec.start")
		case "browser":
			set("container", "container", "browser")
		case "attach":
			set("container", "container", "attach")
		}
	case "docker", "endpoints":
		e.EnvironmentID = id
		if part(0) == "docker" {
			return docker(e, p[min(len(p), 2):], write, verb)
		}
		switch part(2) {
		case "docker":
			return docker(e, p[3:], write, verb)
		case "resource-policy":
			if write {
				set("resource", "resource_policy", verb)
				if part(3) == "rollback" {
					e.Action = "resource_policy.rollback"
				}
			}
		case "traffic":
			if write && part(3) != "preview" {
				set("infrastructure", "haproxy", "change")
			}
		case "", "settings", "vault", "association":
			if write && (part(1) == "" || id > 0 || part(1) == "delete") {
				set("settings", "environment", verb)
				if part(1) == "delete" {
					e.Action = "environment.delete"
				}
			}
		}
	case "stacks":
		e.StackID = id
		switch part(1) {
		case "log-mappings":
			switch part(2) {
			case "sample", "archive":
				if write {
					set("read", "log", "search")
				}
			case "collector":
				if write {
					set("infrastructure", "vector", "change")
					if part(3) == "retention" {
						e.Action = "vector.retention"
					}
				}
			case "runtime":
				if write {
					set("infrastructure", "log", "export")
				}
			case "retention":
				if r.Method == "PUT" {
					set("infrastructure", "log", "retention")
				}
			case "elasticsearch":
				if r.Method == "PUT" {
					set("infrastructure", "log", "elasticsearch")
				}
			case "daily":
				if write {
					set("infrastructure", "log", "daily")
				}
			case "":
				if write {
					set("infrastructure", "log", "mapping")
				}
			}
		case "webhooks":
			if write {
				set("deployment", "webhook", "invoke")
			}
		case "create":
			if write {
				set("stack", "stack", "create")
			}
		default:
			if !write {
				if part(2) == "file" || (part(2) == "configurations" && part(4) == "content") {
					set("read", "stack", "download")
				}
				return
			}
			set("stack", "stack", verb)
			switch part(2) {
			case "start", "stop", "migrate", "associate", "controls", "policy", "vault", "traffic-proposals":
				e.Action = "stack." + part(2)
			case "configurations":
				e.Action = "stack.configuration.upload"
				switch part(4) {
				case "apply", "rollback":
					e.Action = "stack.configuration." + part(4)
				}
				if part(3) == "recover" {
					e.Action = "stack.configuration.recover"
				}
			case "git":
				e.Action = "stack.git.update"
				if part(3) == "review" || part(3) == "redeploy" {
					set("deployment", "stack", part(3))
				}
			case "redeploy":
				set("deployment", "stack", "redeploy")
			}
		}
	default:
		if !write {
			return
		}
		switch part(0) {
		case "settings":
			set("settings", "settings", verb)
		case "users":
			set("security", "user", verb)
			if part(2) == "tokens" {
				set("security", "api_token", verb)
				e.TargetID = ""
				if key := number(part(3)); key > 0 {
					e.TargetID = strconv.Itoa(key)
				}
			}
			if part(2) == "passwd" {
				e.Action = "user.password"
			}
		case "roles":
			if part(1) != "preview" && part(1) != "check" && part(2) != "preview" {
				set("security", "rbac", "change")
			}
		case "teams":
			set("security", "team", verb)
		case "team_memberships":
			set("security", "membership", verb)
		case "resource_controls":
			set("security", "resource_control", verb)
		case "backup":
			set("infrastructure", "backup", "create")
			if part(1) == "s3" && part(2) == "settings" {
				e.Action = "backup.settings"
			}
		case "restore":
			set("infrastructure", "backup", "restore")
		case "webhooks":
			set("stack", "webhook", verb)
			e.TargetID = ""
		case "gitops":
			if part(2) == "test" || part(3) == "test" {
				return
			}
			id = number(part(2))
			switch part(1) {
			case "credentials":
				set("credential", "git_credential", verb)
				if part(3) == "assign" {
					e.Action = "git_credential.assign"
				}
			case "sources":
				set("credential", "git_source", verb)
				if part(3) == "access" {
					e.Action = "git_source.access"
				}
			}
		}
	}
	return
}

func number(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0
	}
	return n
}

var version = regexp.MustCompile(`^v[0-9]+(\.[0-9]+)?$`)
var dockerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func IsDockerName(value string) bool { return dockerName.MatchString(value) }

func docker(e audit.Event, p []string, write bool, verb string) audit.Event {
	if len(p) > 0 && version.MatchString(p[0]) {
		p = p[1:]
	}
	if len(p) < 2 {
		return e
	}
	id, action := p[1], ""
	if len(p) > 2 {
		action = p[2]
	}
	switch p[0] {
	case "containers":
		e.Category, e.TargetType = "container", "container"
		if !write {
			switch action {
			case "archive", "logs", "export":
				e.Category = "read"
				e.Action = "container." + action
			}
		} else if id == "create" || id == "prune" {
			e.Action = "container." + id
			id = ""
		} else {
			switch action {
			case "start", "stop", "kill", "restart", "recreate", "update", "rename", "pause", "unpause", "attach", "archive":
				e.Action = "container." + action
			case "exec":
				e.Action = "container.exec.create"
			case "":
				if verb == "delete" {
					e.Action = "container.delete"
				}
			}
		}
		if dockerName.MatchString(id) {
			e.ContainerID = id
		}
	case "exec":
		if write && action == "start" {
			e.Category, e.TargetType, e.Action = "container", "exec", "container.exec.start"
		}
	case "volumes", "networks":
		if !write {
			return e
		}
		kind := strings.TrimSuffix(p[0], "s")
		e.Category, e.TargetType = kind, kind
		if id == "create" || id == "prune" {
			e.Action = kind + "." + id
			id = ""
		} else if action == "connect" || action == "disconnect" {
			e.Action = kind + "." + action
		} else if verb == "delete" {
			e.Action = kind + ".delete"
		}
	case "browse":
		// V2 stores the selected volume in the query. Capture it only after
		// validation in the proxy. Never persist a file or directory path.
		if action == "" {
			action = id
			id = ""
		}
		e.Category, e.TargetType = "volume", "volume"
		switch action {
		case "put", "mkdir", "delete", "rename":
			if write {
				e.Action = "volume." + action
			}
		case "text":
			if write {
				e.Action = "volume.edit"
			}
		case "get":
			if !write {
				e.Category, e.Action = "read", "volume.download"
			}
		}
	}
	if dockerName.MatchString(id) {
		e.TargetID = id
	}
	return e
}
