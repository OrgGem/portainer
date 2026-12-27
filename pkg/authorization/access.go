package authorization

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	p "github.com/portainer/portainer/api"
)

// ResolveAccess uses a single team source, never a union or a priority ladder.
// A lost selection is a revocation, not an invitation to switch to another role.
func ResolveAccess(d *p.AccessDomain, user p.UserID, teams []p.TeamID) (*p.AccessRole, p.AccessDecision) {
	out := p.AccessDecision{Status: "denied", Reason: "unassigned"}
	if d == nil || user <= 0 {
		return nil, out
	}
	selected, manual := d.Selections[user]
	for _, id := range teams {
		if d.Assignments[id] > 0 {
			out.Sources = append(out.Sources, id)
		}
	}
	slices.Sort(out.Sources)
	out.Sources = slices.Compact(out.Sources)
	if manual {
		out.SelectedTeamID = selected.TeamID
		if selected.Pending || !slices.Contains(out.Sources, selected.TeamID) || d.Assignments[selected.TeamID] != selected.RoleID {
			out.Status, out.Reason = "blocked", "pending"
			return nil, out
		}
		out.RoleID = selected.RoleID
	} else {
		for _, id := range out.Sources {
			if out.RoleID != 0 && out.RoleID != d.Assignments[id] {
				out.Status, out.Reason, out.RoleID = "blocked", "conflict", 0
				return nil, out
			}
			out.RoleID = d.Assignments[id]
		}
	}
	if out.RoleID == 0 {
		return nil, out
	}
	out.Reason = "disabled"
	for i := range d.Roles {
		r := &d.Roles[i]
		if r.ID != out.RoleID {
			continue
		}
		out.RoleName = r.Name
		if !r.Enabled {
			return nil, out
		}
		out.Status, out.Reason = "allowed", "inherited"
		if manual {
			out.Reason = "selected"
		}
		return r, out
	}
	return nil, out
}

var featureList = buildFeatures()
var featureByID = func() map[string]p.AccessFeature {
	m := map[string]p.AccessFeature{}
	for _, f := range featureList {
		m[f.ID] = f
	}
	return m
}()

func buildFeatures() []p.AccessFeature {
	var features []p.AccessFeature
	for _, row := range []string{
		"environment view", "metrics view", "stacks view create edit start stop deploy delete",
		"containers view inspect logs start stop restart pause kill exec !recreate delete",
		"images view pull !build !push delete", "volumes view browse download upload edit mkdir rename deleteFile delete",
		"networks view !create !connect !disconnect delete", "config view upload apply rollback",
		"git view history !request deploy", "credentials use", "vector view !edit !propose",
		"archive view search !download", "traffic view !stats propose", "topology !view !edit !export !share",
		"vault view !propose", "resources !view", "activity !view !export", "rbac !manage", "host !manage",
		"secrets !manage", "git !approve", "infrastructure !apply", "resources !manage",
	} {
		parts := strings.Fields(row)
		group := parts[0]
		for _, op := range parts[1:] {
			name := strings.TrimPrefix(op, "!")
			f := p.AccessFeature{ID: group + "." + name, Group: group, Name: strings.ToUpper(name[:1]) + name[1:], AdminOnly: op != name}
			if f.ID != "environment.view" {
				f.Requires = []string{"environment.view"}
			}
			switch group {
			case "git", "config", "vector", "traffic", "vault", "archive":
				f.Requires = append(f.Requires, "stacks.view")
			}
			if name != "view" && group != "credentials" && !f.AdminOnly {
				f.Requires = append(f.Requires, group+".view")
			}
			switch f.ID {
			case "credentials.use":
				f.Requires = append(f.Requires, "git.view", "stacks.view")
			case "archive.view", "archive.search":
				f.Requires = append(f.Requires, "vector.view")
			case "volumes.upload", "volumes.download", "volumes.edit", "volumes.mkdir", "volumes.rename", "volumes.deleteFile":
				f.Requires = append(f.Requires, "volumes.browse")
			case "config.apply", "config.rollback", "git.deploy", "stacks.create":
				f.Requires = append(f.Requires, "stacks.deploy")
			}
			if name == "deleteFile" {
				f.Name = "Delete file"
			}
			features = append(features, f)
		}
	}
	return features
}

func AccessFeatures() []p.AccessFeature { return slices.Clone(featureList) }

func AccessTemplates() []p.AccessRole {
	var result []p.AccessRole
	add := func(name, scope, permissions string) {
		result = append(result, p.AccessRole{Name: name, Enabled: true, Scope: scope, Permissions: strings.Fields("environment.view " + permissions)})
	}
	const read = "metrics.view stacks.view containers.view networks.view images.view volumes.view"
	const support = read + " containers.logs containers.inspect"
	const operate = support + " containers.start containers.stop containers.restart stacks.start stacks.stop"
	const deploy = "stacks.view stacks.deploy config.view config.upload config.apply config.rollback git.view git.history git.deploy"
	add("Viewer", "all", read)
	add("Helpdesk", "selected", support)
	add("Developer", "selected", support+" config.view git.view git.history containers.restart")
	add("Operator", "selected", operate)
	add("Deployer", "selected", deploy)
	add("Stack Maintainer", "selected", deploy+" stacks.edit stacks.start stacks.stop containers.view containers.logs containers.restart")
	add("Database Operator", "selected", "metrics.view stacks.view containers.view containers.logs containers.start containers.stop volumes.view volumes.browse")
	add("Environment Manager", "all", operate+" stacks.deploy stacks.edit config.view config.upload config.apply config.rollback git.view git.history images.pull")
	return result
}

func validatePermissions(actions, ceiling []string) error {
	seen := map[string]bool{}
	for _, id := range actions {
		f, ok := featureByID[id]
		if !ok || f.AdminOnly || seen[id] || ceiling != nil && !slices.Contains(ceiling, id) {
			return fmt.Errorf("invalid permission %q", id)
		}
		seen[id] = true
	}
	for _, id := range actions {
		for _, req := range featureByID[id].Requires {
			if req != "environment.view" && !seen[req] {
				return fmt.Errorf("%s requires %s", id, req)
			}
		}
	}
	return nil
}

func ValidateAccessRole(r p.AccessRole) error {
	switch strings.ToLower(strings.Join(strings.Fields(r.Name), " ")) {
	case "admin", "administrator", "portainer admin", "portainer administrator", "global administrator", "environment administrator", "environment admin":
		return fmt.Errorf("administrator is reserved for Portainer administrators")
	}
	if r.ID < 0 || r.Version < 0 || strings.TrimSpace(r.Name) == "" || len(r.Name) > 128 || strings.IndexFunc(r.Name, unicode.IsControl) >= 0 || !utf8.ValidString(r.Name) || len(r.Description) > 1024 || len(r.Resources) > 1000 {
		return fmt.Errorf("invalid role name, description or size")
	}
	if !slices.Contains(r.Permissions, "environment.view") {
		return fmt.Errorf("environment.view is required")
	}
	if err := validatePermissions(r.Permissions, nil); err != nil {
		return err
	}
	switch r.Scope {
	case "none":
		if len(r.Resources) > 0 {
			return fmt.Errorf("scope none cannot have resources")
		}
	case "selected", "all":
	default:
		return fmt.Errorf("invalid resource scope")
	}
	seen := map[[4]string]bool{}
	for _, v := range r.Resources {
		if v.ID == "" || strings.TrimSpace(v.ID) != v.ID || len(v.ID) > 256 || strings.ContainsAny(v.ID, "/\\\x00\n\r") || v.StackID != 0 {
			return fmt.Errorf("invalid resource ID")
		}
		if (v.Kind == "service") != (v.Service != "") || strings.TrimSpace(v.Service) != v.Service || len(v.Service) > 128 || strings.ContainsAny(v.Service, "/\\\x00\n\r") {
			return fmt.Errorf("invalid service")
		}
		switch v.Kind {
		case "stack", "service":
			n, err := strconv.Atoi(v.ID)
			if v.EndpointID <= 0 || n <= 0 || err != nil || strconv.Itoa(n) != v.ID {
				return fmt.Errorf("invalid stack identity")
			}
		case "container", "network", "volume", "image":
			if v.EndpointID != 0 {
				return fmt.Errorf("Docker resources are scoped to the daemon")
			}
		default:
			return fmt.Errorf("invalid resource kind")
		}
		k := [4]string{v.Kind, v.ID, strconv.Itoa(int(v.EndpointID)), v.Service}
		if seen[k] {
			return fmt.Errorf("duplicate resource")
		}
		seen[k] = true
		if err := validatePermissions(v.Permissions, r.Permissions); err != nil {
			return err
		}
	}
	return nil
}

func featurePermitted(actions []string, action string) bool {
	f, ok := featureByID[action]
	if !ok || f.AdminOnly || !slices.Contains(actions, action) {
		return false
	}
	for _, dep := range f.Requires {
		if dep != "environment.view" && !slices.Contains(actions, dep) {
			return false
		}
	}
	return true
}

func (a *StandaloneAccess) AllowsFeature(action string) bool {
	if a == nil || a.Domain == nil || a.CustomRole == nil || !a.CustomRole.Enabled {
		return false
	}
	r := a.CustomRole
	if r.Scope == "none" && action != "environment.view" && action != "metrics.view" {
		return false
	}
	return slices.Contains(r.Permissions, "environment.view") && featurePermitted(r.Permissions, action)
}

func matchResource(v, t p.AccessResource) int {
	if v.Kind == "stack" || v.Kind == "service" {
		if v.EndpointID != t.EndpointID {
			return 0
		}
		id := t.ID
		if t.Kind == "container" && t.StackID > 0 {
			id = strconv.Itoa(int(t.StackID))
		} else if t.Kind != "stack" && t.Kind != "service" {
			return 0
		}
		if v.ID != id {
			return 0
		}
		if v.Kind == "stack" {
			return 1
		}
		if v.Service == t.Service && t.Service != "" {
			return 2
		}
		return 0
	}
	if v.Kind == t.Kind && v.ID == t.ID {
		return 3
	}
	return 0
}

func (a *StandaloneAccess) Allows(action string, t p.AccessResource) bool {
	if !a.AllowsFeature(action) {
		return false
	}
	if t.Kind == "" {
		return true
	}
	r := a.CustomRole
	if t.ID == "" || r.Scope == "none" {
		return false
	}
	best := 0
	var actions []string
	for _, v := range r.Resources {
		if score := matchResource(v, t); score > best {
			best = score
			actions = v.Permissions
		}
	}
	if best == 0 {
		return r.Scope == "all"
	}
	return actions == nil || featurePermitted(actions, action)
}

func DecideAccess(d *p.AccessDomain, user p.UserID, teams []p.TeamID, action string, target p.AccessResource) p.AccessDecision {
	role, out := ResolveAccess(d, user, teams)
	if role == nil {
		return out
	}
	a := StandaloneAccess{Domain: d, CustomRole: role}
	if !a.AllowsFeature(action) {
		out.Status, out.Reason = "denied", "permission"
	} else if !a.Allows(action, target) {
		out.Status, out.Reason = "denied", "scope"
	}
	return out
}
