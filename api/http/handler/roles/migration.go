package roles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/gitops/workflows"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/portainer/portainer/pkg/authorization"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
)

func describe(r *p.AccessRole, decision p.AccessDecision) string {
	if r == nil {
		return "No access (" + decision.Reason + ")"
	}
	name := fmt.Sprintf("%s v%d (%s)", r.Name, r.Version, r.Scope)
	if decision.SelectedTeamID != 0 {
		name += fmt.Sprintf(" via group %d", decision.SelectedTeamID)
	}
	return name
}

func (pl *plan) differences(d *p.AccessDomain) {
	old := pl.old[d.ID]
	for _, u := range pl.Users {
		if u.Admin {
			continue
		}
		before, prev := authorization.ResolveAccess(&old, u.ID, pl.oldMembers[u.ID])
		after, next := authorization.ResolveAccess(d, u.ID, pl.members[u.ID])
		from, to := describe(before, prev), describe(after, next)
		if from == to && slices.Equal(prev.Sources, next.Sources) {
			continue
		}
		if d.Mode == "comparison" {
			from += " (proposed)"
			to += " (proposed)"
		}
		if next.Reason == "conflict" {
			pl.conflict = true
		}
		pl.Changes = append(pl.Changes, difference{d.ID, u.ID, from, to, next.Reason})
	}
}

// Legacy ACLs are not overwritten at cutover. The snapshot binds the exact
// fallback identities, grants and role configuration. Never roll back to a
// changed ACL or silently re-enable a revoked membership.
type baseline struct {
	policies  map[p.StandaloneRole]*p.StandaloneRolePolicy
	controls  map[string]p.ResourceControl
	protected map[p.EndpointID]bool
}

func (pl *plan) baseline(tx dataservices.DataStoreTx, d *p.AccessDomain) (*baseline, error) {
	b := &baseline{map[p.StandaloneRole]*p.StandaloneRolePolicy{}, map[string]p.ResourceControl{}, map[p.EndpointID]bool{}}
	controls, err := tx.ResourceControl().ReadAll()
	if err != nil {
		return nil, err
	}
	for _, role := range roleKeys {
		b.policies[role], err = authorization.ReadStandalonePolicy(tx, role)
		if err != nil {
			return nil, err
		}
	}
	relevantTeams := map[p.TeamID]bool{}
	relevantUsers := map[p.UserID]bool{}
	collect := func(users p.UserAccessPolicies, teams p.TeamAccessPolicies) {
		for id := range users {
			relevantUsers[id] = true
		}
		for id := range teams {
			relevantTeams[id] = true
		}
	}
	var grants []any
	for _, id := range d.Endpoints {
		ep := pl.endpoints[id]
		group := pl.groups[ep.GroupID]
		collect(ep.UserAccessPolicies, ep.TeamAccessPolicies)
		collect(group.UserAccessPolicies, group.TeamAccessPolicies)
		grants = append(grants, []any{id, ep.GroupID, ep.UserAccessPolicies, ep.TeamAccessPolicies, group.UserAccessPolicies, group.TeamAccessPolicies})
		if n := len(ep.UserAccessPolicies) + len(group.UserAccessPolicies); n > 0 {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("Environment %d has %d direct user grants. Assign groups explicitly before enforcement.", id, n))
		}
		prefix := strconv.Itoa(int(id)) + "_"
		public, restricted := 0, 0
		for _, c := range controls {
			if c.Type != p.StackResourceControl || !strings.HasPrefix(c.ResourceID, prefix) {
				continue
			}
			b.controls[c.ResourceID] = c
			for _, ua := range c.UserAccesses {
				relevantUsers[ua.UserID] = true
			}
			for _, ta := range c.TeamAccesses {
				relevantTeams[ta.TeamID] = true
			}
			if c.Public {
				public++
			}
			if c.StackPolicy != nil {
				restricted++
				b.protected[id] = true
				for _, g := range c.StackPolicy.Grants {
					if g.TeamID != 0 {
						relevantTeams[g.TeamID] = true
					}
					if g.UserID != 0 {
						relevantUsers[g.UserID] = true
					}
				}
			}
		}
		if public+restricted > 0 {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("Environment %d has %d public stacks and %d stack policies. Enforced roles replace legacy ownership and actions.", id, public, restricted))
		}
	}
	for id := range d.Assignments {
		relevantTeams[id] = true
	}
	var memberships []p.AccessMember
	for _, m := range pl.Members {
		if relevantTeams[m.TeamID] {
			relevantUsers[m.UserID] = true
			memberships = append(memberships, m)
		}
	}
	var pending []p.AccessMember
	for _, m := range pl.Pending {
		if relevantTeams[m.TeamID] {
			pending = append(pending, m)
		}
	}
	var users []account
	for _, a := range pl.Users {
		if relevantUsers[a.ID] {
			users = append(users, a)
		}
	}
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode([]any{d.ID, d.DaemonID, d.Endpoints, d.Roles, d.Assignments, d.Selections, grants, users, memberships, pending, b.policies, b.controls}); err != nil {
		return nil, err
	}
	pl.fingerprint = hex.EncodeToString(hash.Sum(nil))
	return b, nil
}

func (pl *plan) migrate(tx dataservices.DataStoreTx, d *p.AccessDomain) error {
	old := pl.old[d.ID]
	if pl.Action == "rollback" && old.Mode != "enforced" || pl.Action == "enforce" && old.Mode != "comparison" || pl.Action == "compare" && old.Mode == "enforced" {
		return httperror.Conflict("The migration does not match the current environment mode", nil)
	}
	if pl.Action == "link" && slices.Equal(old.Endpoints, d.Endpoints) {
		return httperror.BadRequest("No changes to linked environments", nil)
	}
	b, err := pl.baseline(tx, d)
	if err != nil {
		return err
	}
	switch pl.Action {
	case "enforce":
		d.Mode, d.Snapshot = "enforced", pl.fingerprint
		pl.Warnings = append(pl.Warnings, "Enforcement replaces legacy access for all linked environments. Unassigned users will lose access.")
	case "rollback":
		if d.Snapshot == "" || d.Snapshot != pl.fingerprint {
			return httperror.Conflict("The access snapshot changed. Automatic rollback would risk restoring revoked access.", nil)
		}
		d.Mode, d.Snapshot = "comparison", ""
		pl.Warnings = append(pl.Warnings, "Rollback restores legacy permissions and unattended deployment rules. Environment roles remain available for comparison.")
	case "link":
		pl.Warnings = append(pl.Warnings, "All linked environments will share this daemon's role assignments.")
		if old.Mode == "enforced" {
			pl.Warnings = append(pl.Warnings, "The original rollback snapshot does not cover the changed environment list.")
		}
	default:
		pl.Warnings = append(pl.Warnings, "Comparison keeps legacy permissions active. No user or team is granted a role automatically.")
	}
	if err := pl.automation(tx, d, b); err != nil {
		return err
	}
	for _, ep := range d.Endpoints {
		for _, u := range pl.Users {
			if u.Admin {
				continue
			}
			a := pl.legacy(ep, u.ID, pl.members[u.ID])
			r, decision := authorization.ResolveAccess(d, u.ID, pl.members[u.ID])
			if decision.Reason == "conflict" {
				pl.conflict = true
			}
			if a == nil && decision.Reason == "unassigned" {
				continue
			}
			before, after := "No access", describe(r, decision)
			if a != nil {
				before = string(a.Role)
				if a.Source.TeamID == 0 {
					before += " (direct)"
				} else {
					before += fmt.Sprintf(" via group %d", a.Source.TeamID)
				}
				if a.Explicit && (b.policies[a.Role] == nil || !b.policies[a.Role].Enabled) {
					before += " (disabled)"
				}
			}
			var previous, next []string
			for _, stack := range pl.Stacks {
				if stack.EndpointID != ep {
					continue
				}
				legacy, proposed := pl.compareStack(d, u.ID, b, a, stack)
				if legacy == proposed {
					continue
				}
				previous = append(previous, stack.Name+" ["+legacy+"]")
				next = append(next, stack.Name+" ["+proposed+"]")
			}
			if len(previous) > 0 {
				before += " · " + strings.Join(previous, ", ")
				after += " · " + strings.Join(next, ", ")
			}
			reason := decision.Reason
			if pl.Action == "rollback" {
				before, after = after, before
				reason = "legacy"
			}
			pl.Changes = append(pl.Changes, difference{ep, u.ID, before, after, reason})
		}
	}
	return nil
}

func (pl *plan) compareStack(d *p.AccessDomain, user p.UserID, b *baseline, a *authorization.StandaloneAccess, s workload) (string, string) {
	teams := pl.members[user]
	rc, found := b.controls[stackutils.ResourceControlID(s.EndpointID, s.Name)]
	visible := a != nil && (a.AllResources() && !found || authorization.StandaloneResourceAccess(a, user, teams, &rc))
	target := p.AccessResource{Kind: "stack", ID: strconv.Itoa(int(s.ID)), EndpointID: s.EndpointID}
	var old, next []string
	for _, action := range []p.StackAction{p.StackView, p.StackConfigUpload, p.StackConfigApply, p.StackDeploy, p.StackEdit} {
		key := authorization.StackActionFeature(action)
		ok := authorization.DecideAccess(d, user, teams, key, target).Status == "allowed"
		if action == p.StackEdit {
			ok = ok && authorization.DecideAccess(d, user, teams, "stacks.deploy", target).Status == "allowed"
		}
		if ok {
			next = append(next, string(action))
		}
		if !visible {
			continue
		}
		if a.Explicit && (!authorization.StandaloneStackActionAllowed(a.Role, action) || !authorization.RoleFeatureAllowed(b.policies[a.Role], a.Role, "environment.view", "stacks.view", key)) {
			continue
		}
		if rc.StackPolicy == nil {
			if action == p.StackConfigUpload || action == p.StackConfigApply || action != p.StackView && !a.EnvironmentAdmin() && b.protected[s.EndpointID] {
				continue
			}
		} else if !a.EnvironmentAdmin() && !authorization.UserCanPerformStackAction(user, teams, &rc, action) {
			continue
		}
		if action == p.StackEdit && !slices.Contains(old, string(p.StackDeploy)) {
			continue
		}
		old = append(old, string(action))
	}
	return strings.Join(old, ", "), strings.Join(next, ", ")
}

func (pl *plan) automation(tx dataservices.DataStoreTx, d *p.AccessDomain, b *baseline) error {
	hooks, err := tx.Webhook().ReadAll()
	if err != nil {
		return err
	}
	impact := func(ep p.EndpointID, approval bool) string {
		if approval {
			return "Change detection only. Git approval is still required."
		}
		env := pl.endpoints[ep]
		g := pl.groups[env.GroupID]
		if b.protected[ep] || authorization.HasStandalonePolicies(env.UserAccessPolicies, env.TeamAccessPolicies) || authorization.HasStandalonePolicies(g.UserAccessPolicies, g.TeamAccessPolicies) {
			return "Already restricted by legacy policy."
		}
		if pl.Action == "rollback" {
			return "Unattended deployment may resume."
		}
		return "Unattended deployment blocked under enforcement."
	}
	for _, hook := range hooks {
		if !slices.Contains(d.Endpoints, hook.EndpointID) {
			continue
		}
		pl.Automation = append(pl.Automation, automation{hook.EndpointID, 0, fmt.Sprintf("Webhook #%d", hook.ID), "Public Docker webhook", impact(hook.EndpointID, false)})
	}
	for _, id := range slices.Sorted(maps.Keys(pl.stacks)) {
		s := pl.stacks[id]
		if !slices.Contains(d.Endpoints, s.EndpointID) {
			continue
		}
		add := func(kind string) {
			effect := impact(s.EndpointID, s.GitApprovalRequired)
			switch s.DeploymentMode {
			case "manual":
				effect = "Manual mode ignores unattended triggers."
			case "automatic":
				effect = "Save the deployment identity again after switching enforcement mode."
			}
			pl.Automation = append(pl.Automation, automation{s.EndpointID, id, s.Name, kind, effect})
		}
		if s.AutoUpdate != nil && s.AutoUpdate.Webhook != "" {
			add("Public Git webhook")
		}
		if s.WorkflowID != 0 {
			src, _, err := workflows.GitSourceAndArtifactForStack(tx, source.InsecureNewAdminContext(), s.WorkflowID, s.ID)
			if err != nil || src == nil {
				pl.Warnings = append(pl.Warnings, fmt.Sprintf("Unable to verify polling for stack %d. Review its Git workflow.", id))
			} else if src.Interval != "" {
				add("Git polling")
			}
		} else if s.AutoUpdate != nil && s.AutoUpdate.JobID != "" {
			add("Scheduled deployment")
		}
	}
	return nil
}

// Discard is also a safe escape hatch for a comparison whose Docker snapshot
// disappeared or changed. An enforced domain must first pass rollback checks.
func (pl *plan) discard() error {
	d, err := pl.domain(pl.EndpointID)
	if err != nil {
		return err
	}
	if d.Mode != "comparison" {
		return httperror.Conflict("Only a draft comparison can be discarded", nil)
	}
	if len(pl.change.Selections) > 0 {
		return httperror.BadRequest("A discarded comparison cannot include selections", nil)
	}
	pl.touch(d)
	pl.Domain = &p.AccessDomain{ID: d.ID, DaemonID: d.DaemonID, Endpoints: d.Endpoints, Mode: "legacy"}
	pl.Warnings = []string{fmt.Sprintf("Discard %d draft roles, %d assignments and %d source decisions for all linked environments. Legacy permissions stay active.", len(d.Roles), len(d.Assignments), len(d.Selections))}
	pl.RequiresAcknowledgement = true
	delete(pl.state.Domains, d.ID)
	return nil
}

// Memberships are shared by the entire instance, including non-Docker
// environments. A comparison does not replace those grants until enforcement.
func (pl *plan) membershipImpact(tx dataservices.DataStoreTx, u account) error {
	if u.Admin {
		pl.Warnings = append(pl.Warnings, "This account remains a Portainer administrator with full access.")
		return nil
	}
	var grants []any
	for _, id := range slices.Sorted(maps.Keys(pl.endpoints)) {
		ep := pl.endpoints[id]
		group := pl.groups[ep.GroupID]
		_, direct := ep.TeamAccessPolicies[pl.TeamID]
		_, inherited := group.TeamAccessPolicies[pl.TeamID]
		if !direct && !inherited {
			continue
		}
		mode := "legacy"
		if domain := authorization.DomainFor(pl.state, id); domain != nil {
			if domain.Mode == "enforced" {
				continue
			}
			mode = domain.Mode
		}
		grants = append(grants, []any{id, ep.UserAccessPolicies, ep.TeamAccessPolicies, group.UserAccessPolicies, group.TeamAccessPolicies})
		if !authorization.SupportsStandaloneRoles(&ep) {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("Environment %s (#%d) is outside standalone roles. This group has an existing environment or environment-group grant.", ep.Name, id))
			continue
		}
		legacy := func(teams []p.TeamID) string {
			if a := pl.legacy(id, u.ID, teams); a != nil {
				return string(a.Role)
			}
			return "No access"
		}
		before, after := legacy(pl.oldMembers[u.ID]), legacy(pl.members[u.ID])
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s (#%d, %s) has active legacy permissions for %s. %s → %s.", ep.Name, id, mode, u.Name, before, after))
	}
	controls, err := tx.ResourceControl().ReadAll()
	if err != nil {
		return err
	}
	for _, rc := range controls {
		if slices.ContainsFunc(rc.TeamAccesses, func(a p.TeamResourceAccess) bool { return a.TeamID == pl.TeamID }) ||
			rc.StackPolicy != nil && slices.ContainsFunc(rc.StackPolicy.Grants, func(g p.StackAccessGrant) bool { return g.TeamID == pl.TeamID }) {
			grants = append(grants, rc)
		}
	}
	pl.Warnings = append(pl.Warnings, "Group membership can also affect legacy resource ownership, Git credentials, sources and registries across Portainer.")
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(grants); err != nil {
		return err
	}
	pl.fingerprint = hex.EncodeToString(hash.Sum(nil))
	return nil
}
