package roles

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/pkg/authorization"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

type assignment struct {
	EndpointID p.EndpointID
	TeamID     p.TeamID
	RoleID     int
}
type selection struct {
	EndpointID p.EndpointID
	UserID     p.UserID
	TeamID     p.TeamID
}
type change struct {
	Revision int
	// Preview first, then repeat the same request with its token and acknowledgement.
	Action      string `enums:"role.create,role.update,role.delete,assign,select,member.add,member.remove,member.reject,compare,enforce,rollback,link,discard"`
	Reason      string
	Token       string
	Acknowledge bool
	EndpointID  p.EndpointID
	TeamID      p.TeamID
	UserID      p.UserID
	RoleID      int
	Role        *p.AccessRole
	Assignments []assignment
	Selections  []selection
}

type difference struct {
	EndpointID            p.EndpointID
	UserID                p.UserID
	Before, After, Reason string
}

type automation struct {
	EndpointID         p.EndpointID
	StackID            p.StackID
	Name, Kind, Impact string
}

type preview struct {
	Token                   string
	Revision                int
	RequiresAcknowledgement bool
	Warnings                []string
	Changes                 []difference
	Automation              []automation
	Domain                  *p.AccessDomain
}

func (c change) validate(r *http.Request, actions []string) error {
	if len(actions) > 0 && !slices.Contains(actions, c.Action) {
		return fmt.Errorf("unexpected action")
	}
	if len(c.Reason) > 512 || len(c.Assignments) > 1024 || len(c.Selections) > 4096 {
		return fmt.Errorf("change is too large")
	}
	if len(c.Assignments) > 0 && (c.Action != "assign" || c.EndpointID != 0 || c.TeamID != 0 || c.RoleID != 0) {
		return fmt.Errorf("provide either a single assignment or an assignment list")
	}
	if c.Action == "select" && len(c.Selections) > 0 {
		return fmt.Errorf("provide a single selection")
	}
	if (c.Action == "role.create" || c.Action == "role.update") != (c.Role != nil) {
		return fmt.Errorf("unexpected or missing role")
	}
	member := strings.HasPrefix(c.Action, "member.")
	if member && c.EndpointID != 0 || !member && c.Action != "select" && c.UserID != 0 || c.RoleID != 0 && c.Action != "assign" && c.Action != "role.delete" || c.TeamID != 0 && !member && c.Action != "select" && c.Action != "assign" {
		return fmt.Errorf("unexpected identifier for this action")
	}
	vars := mux.Vars(r)
	if id, ok := vars["id"]; ok && id != strconv.Itoa(int(c.EndpointID)) {
		return fmt.Errorf("environment ID mismatch")
	}
	if id, ok := vars["roleId"]; ok {
		roleID := c.RoleID
		if c.Role != nil {
			roleID = c.Role.ID
		}
		if id != strconv.Itoa(roleID) {
			return fmt.Errorf("role ID mismatch")
		}
	}
	return nil
}

// The process-local key invalidates outstanding previews on restart. The
// signed payload includes the actor, intended write and its recomputed impact.
var previewKey = func() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}()

func sign(actor p.UserID, c change, result *preview, in *inventory, context string) (string, error) {
	c.Token, c.Acknowledge = "", false
	mac := hmac.New(sha256.New, previewKey)
	if err := json.NewEncoder(mac).Encode([]any{actor, c, result, context, in.Environments, in.Users, in.Teams, in.Members, in.Pending, in.External, in.Stacks, in.state.Domains}); err != nil {
		return "", err
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (h *Handler) change(w http.ResponseWriter, r *http.Request, apply bool, actions ...string) *httperror.HandlerError {
	actor, err := security.RetrieveTokenData(r)
	if err != nil || actor == nil || actor.Role != p.AdministratorRole {
		return httperror.Forbidden("Portainer administrator required", err)
	}
	var c change
	if e := decode(w, r, &c); e != nil {
		return e
	}
	if err := c.validate(r, actions); err != nil {
		return httperror.BadRequest("Invalid change", err)
	}
	run := h.DataStore.ViewTx
	if apply {
		run = h.DataStore.UpdateTx
	}
	var result *preview
	err = run(func(tx dataservices.DataStoreTx) error {
		in, err := readInventory(tx)
		if err != nil {
			return err
		}
		if !in.users[actor.ID].Admin {
			return httperror.Forbidden("Portainer administrator required", nil)
		}
		if in.Revision != c.Revision {
			return httperror.Conflict("Access changed. Reload the matrix and preview again.", nil)
		}
		pl := newPlan(in, c)
		if err := pl.prepare(tx); err != nil {
			return err
		}
		result = pl.preview
		result.Token, err = sign(actor.ID, c, result, in, pl.fingerprint)
		if err != nil {
			return err
		}
		if !apply {
			return nil
		}
		if !hmac.Equal([]byte(result.Token), []byte(c.Token)) {
			return httperror.Conflict("This preview is missing or out of date. Preview the change again.", nil)
		}
		if result.RequiresAcknowledgement && !c.Acknowledge {
			return httperror.BadRequest("Acknowledge the impact before applying this change", nil)
		}
		if c.Action == "enforce" && pl.conflict {
			return httperror.Conflict("Resolve conflicting group roles before enforcement", nil)
		}
		if err := pl.save(tx, actor.ID); err != nil {
			return err
		}
		result.Revision = in.state.Revision
		result.Token = ""
		return nil
	})
	if err != nil {
		return response.TxErrorResponse(err)
	}
	if apply {
		trace.Enrich(r.Context(), func(e *audit.Event) {
			switch c.Action {
			case "role.create", "role.update", "role.delete", "assign", "select", "member.add", "member.remove", "member.reject", "compare", "enforce", "rollback", "link", "discard":
				e.Action = "rbac." + c.Action
			}
			e.EnvironmentID = int(c.EndpointID)
			id := c.RoleID
			if c.Role != nil {
				id = c.Role.ID
			}
			if id > 0 {
				e.TargetType = "role"
				e.TargetID = strconv.Itoa(id)
			}
			if c.TeamID > 0 {
				trace.ChangeInt(e, "teamId", 0, int(c.TeamID))
			}
			if c.UserID > 0 {
				trace.ChangeInt(e, "userId", 0, int(c.UserID))
			}
			trace.ChangeInt(e, "assignments", 0, len(c.Assignments))
			trace.ChangeInt(e, "affectedUsers", 0, len(result.Changes))
			trace.ChangeInt(e, "revision", c.Revision, result.Revision)
			e.Revision = strconv.Itoa(result.Revision)
		})
	}
	if apply && h.ReconcileMemberships != nil && (c.Action == "member.add" || c.Action == "member.remove") {
		h.ReconcileMemberships(c.UserID, c.TeamID)
	}
	return response.JSON(w, result)
}

// Changes are planned against the transaction's detached data, so preview and
// apply follow the same code. Only save performs writes, in one transaction.
type plan struct {
	*inventory
	change
	*preview
	old         map[p.EndpointID]p.AccessDomain
	oldMembers  map[p.UserID][]p.TeamID
	fingerprint string
	conflict    bool
}

func newPlan(in *inventory, c change) *plan {
	return &plan{inventory: in, change: c, preview: &preview{Revision: in.Revision}, old: map[p.EndpointID]p.AccessDomain{}, oldMembers: maps.Clone(in.members)}
}

func (pl *plan) touch(d *p.AccessDomain) {
	if _, exists := pl.old[d.ID]; exists {
		return
	}
	old := *d
	pl.old[d.ID] = old
	d.Roles = slices.Clone(old.Roles)
	d.Assignments = make(map[p.TeamID]int, len(old.Assignments))
	maps.Copy(d.Assignments, old.Assignments)
	d.Selections = make(map[p.UserID]p.AccessSelection, len(old.Selections))
	maps.Copy(d.Selections, old.Selections)
}

// All aliases of the same Docker daemon must share a policy. Never let a
// reused endpoint ID silently transfer a role to a replacement daemon.
func (pl *plan) editable(id p.EndpointID, init bool) (*p.AccessDomain, error) {
	d, err := pl.domain(id)
	if err != nil {
		return nil, err
	}
	if d.Mode == "legacy" && !init {
		return nil, httperror.BadRequest("Start comparison for this environment first", nil)
	}
	if d.DaemonID == "" {
		return nil, httperror.Conflict("Refresh the standalone Docker snapshot to verify the daemon ID", nil)
	}
	var aliases []p.EndpointID
	for _, ep := range pl.Environments {
		if ep.DaemonID == d.DaemonID {
			if ep.DomainID != d.ID {
				return nil, httperror.Conflict("Another access domain already uses this daemon", nil)
			}
			aliases = append(aliases, ep.ID)
		} else if slices.Contains(d.Endpoints, ep.ID) {
			return nil, httperror.Conflict("Docker daemon identity changed. Review linked environments.", nil)
		}
	}
	if !slices.Contains(aliases, d.ID) {
		return nil, httperror.Conflict("Primary environment is missing", nil)
	}
	pl.touch(d)
	if !slices.Equal(d.Endpoints, aliases) {
		if pl.Action != "link" && (pl.Action != "compare" || d.Mode == "enforced") {
			return nil, httperror.Conflict("Linked environments changed. Review the comparison first.", nil)
		}
		d.Endpoints = aliases
	}
	if d.Mode == "legacy" {
		d.Mode = "comparison"
		pl.state.Domains[d.ID] = d
	}
	return d, nil
}

func (pl *plan) prepare(tx dataservices.DataStoreTx) error {
	switch pl.Action {
	case "discard":
		return pl.discard()
	case "member.add", "member.remove", "member.reject":
		if err := pl.membership(tx); err != nil {
			return err
		}
	case "assign":
		if err := pl.assign(); err != nil {
			return err
		}
	case "select":
		if err := pl.selectSource(selection{pl.EndpointID, pl.UserID, pl.TeamID}); err != nil {
			return err
		}
	case "role.create", "role.update", "role.delete", "compare", "enforce", "rollback", "link":
		d, err := pl.editable(pl.EndpointID, pl.Action == "compare" || pl.Action == "role.create")
		if err != nil {
			return err
		}
		if strings.HasPrefix(pl.Action, "role.") {
			if err := pl.editRole(d); err != nil {
				return err
			}
		}
	default:
		return httperror.BadRequest("Unknown action", nil)
	}
	pl.revokeSelections()
	seen := map[[2]int]bool{}
	for _, sel := range pl.change.Selections {
		d, err := pl.domain(sel.EndpointID)
		if err != nil {
			return err
		}
		key := [2]int{int(d.ID), int(sel.UserID)}
		if seen[key] {
			return httperror.BadRequest("Duplicate selection for a user on this daemon", nil)
		}
		seen[key] = true
		if _, changed := pl.old[d.ID]; !changed || pl.Action == "rollback" {
			return httperror.BadRequest("Selections must target an affected environment", nil)
		}
		if err := pl.selectSource(sel); err != nil {
			return err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(pl.old)) {
		d := pl.state.Domains[id]
		if len(pl.old) == 1 {
			pl.Domain = d
		}
		switch pl.Action {
		case "compare", "enforce", "rollback", "link":
			if err := pl.migrate(tx, d); err != nil {
				return err
			}
		default:
			pl.differences(d)
		}
	}
	if pl.conflict {
		pl.Warnings = append(pl.Warnings, "Conflicting roles block access. Select a source group for each affected user.")
	}
	if len(pl.Changes) > 0 || len(pl.Warnings) > 0 || len(pl.Automation) > 0 {
		pl.RequiresAcknowledgement = true
	}
	return nil
}

func roleIndex(d *p.AccessDomain, id int) int {
	return slices.IndexFunc(d.Roles, func(r p.AccessRole) bool { return r.ID == id })
}

func (pl *plan) editRole(d *p.AccessDomain) error {
	if pl.Action == "role.delete" {
		i := roleIndex(d, pl.RoleID)
		if i < 0 {
			return httperror.NotFound("Role not found", nil)
		}
		for _, role := range d.Assignments {
			if role == pl.RoleID {
				return httperror.Conflict("Remove group assignments before deleting a role", nil)
			}
		}
		d.Roles = slices.Delete(d.Roles, i, i+1)
		return nil
	}
	r := *pl.Role
	r.Name = strings.TrimSpace(r.Name)
	if pl.Action == "role.create" {
		if r.ID != 0 || r.Version != 0 {
			return httperror.BadRequest("New roles cannot set ID or version", nil)
		}
		r.ID = pl.inventory.Revision + 1
		for _, other := range d.Roles {
			r.ID = max(r.ID, other.ID+1)
		}
		r.Version = 1
	} else {
		i := roleIndex(d, r.ID)
		if i < 0 {
			return httperror.NotFound("Role not found", nil)
		}
		if d.Roles[i].Version != r.Version {
			return httperror.Conflict("Role changed. Reload before saving.", nil)
		}
		r.Version++
	}
	if err := authorization.ValidateAccessRole(r); err != nil {
		return httperror.BadRequest("Invalid role", err)
	}
	for _, resource := range r.Resources {
		if resource.EndpointID != 0 && !slices.Contains(d.Endpoints, resource.EndpointID) {
			return httperror.BadRequest("Resource belongs to another environment", nil)
		}
		if resource.Kind == "stack" || resource.Kind == "service" {
			id, err := strconv.Atoi(resource.ID)
			if err != nil || pl.stacks[p.StackID(id)].EndpointID != resource.EndpointID {
				return httperror.BadRequest("Stack is not registered in this environment", nil)
			}
		}
	}
	for _, other := range d.Roles {
		if other.ID != r.ID && strings.EqualFold(other.Name, r.Name) {
			return httperror.Conflict("Role name is already in use", nil)
		}
	}
	if pl.Action == "role.create" {
		d.Roles = append(d.Roles, r)
	} else {
		d.Roles[roleIndex(d, r.ID)] = r
	}
	return nil
}

func (pl *plan) assign() error {
	rows := pl.change.Assignments
	if len(rows) == 0 {
		rows = []assignment{{pl.EndpointID, pl.TeamID, pl.RoleID}}
	}
	seen := map[[2]int]bool{}
	for _, row := range rows {
		d, err := pl.editable(row.EndpointID, false)
		if err != nil {
			return err
		}
		key := [2]int{int(d.ID), int(row.TeamID)}
		if seen[key] {
			return httperror.BadRequest("One assignment per group and daemon", nil)
		}
		seen[key] = true
		if row.RoleID == 0 {
			if d.Assignments[row.TeamID] == 0 {
				return httperror.NotFound("Assignment not found", nil)
			}
			delete(d.Assignments, row.TeamID)
			continue
		}
		if !pl.teams[row.TeamID] {
			return httperror.NotFound("Group not found", nil)
		}
		i := roleIndex(d, row.RoleID)
		if i < 0 || !d.Roles[i].Enabled {
			return httperror.BadRequest("Select an enabled role in this environment", nil)
		}
		d.Assignments[row.TeamID] = row.RoleID
	}
	return nil
}

func (pl *plan) selectSource(sel selection) error {
	d, err := pl.editable(sel.EndpointID, false)
	if err != nil {
		return err
	}
	u, ok := pl.users[sel.UserID]
	if !ok || u.Admin {
		return httperror.BadRequest("Select a regular user", nil)
	}
	if sel.TeamID == 0 {
		if d.Selections[u.ID].Pending {
			return httperror.BadRequest("Choose a valid source for pending access", nil)
		}
		delete(d.Selections, u.ID)
		return nil
	}
	role := d.Assignments[sel.TeamID]
	i := roleIndex(d, role)
	if i < 0 || !d.Roles[i].Enabled || !slices.Contains(pl.members[u.ID], sel.TeamID) {
		return httperror.BadRequest("Choose a group the user belongs to with an enabled role", nil)
	}
	d.Selections[u.ID] = p.AccessSelection{RoleID: role, TeamID: sel.TeamID}
	return nil
}

// A removed assignment or membership must not cause an automatic switch to
// another group, even when that other group is now the only one remaining.
func (pl *plan) revokeSelections() {
	for id, old := range pl.old {
		d := pl.state.Domains[id]
		for user, sel := range d.Selections {
			if sel.Pending {
				continue
			}
			if d.Assignments[sel.TeamID] != sel.RoleID || !slices.Contains(pl.members[user], sel.TeamID) {
				d.Selections[user] = p.AccessSelection{Pending: true}
			}
		}
		for _, a := range pl.Users {
			if a.Admin {
				continue
			}
			if _, exists := d.Selections[a.ID]; exists {
				continue
			}
			_, prev := authorization.ResolveAccess(&old, a.ID, pl.oldMembers[a.ID])
			if prev.Reason != "conflict" {
				continue
			}
			if role, _ := authorization.ResolveAccess(d, a.ID, pl.members[a.ID]); role != nil {
				d.Selections[a.ID] = p.AccessSelection{Pending: true}
			}
		}
	}
}

func (pl *plan) membership(tx dataservices.DataStoreTx) error {
	user, ok := pl.users[pl.UserID]
	if !ok || !pl.teams[pl.TeamID] {
		return httperror.NotFound("Group or user not found", nil)
	}
	matches := func(m p.AccessMember) bool { return m.UserID == pl.UserID && m.TeamID == pl.TeamID }
	current := pl.members[user.ID]
	member := slices.Contains(current, pl.TeamID)
	pending := slices.ContainsFunc(pl.state.Pending, matches)
	switch pl.Action {
	case "member.add":
		if member {
			return httperror.Conflict("User is already a member", nil)
		}
		pl.members[user.ID] = append(slices.Clone(current), pl.TeamID)
		for _, m := range pl.state.Pending {
			if matches(m) {
				pl.state.External = append(pl.state.External, m)
			}
		}
	case "member.remove":
		if !member {
			return httperror.NotFound("Membership not found", nil)
		}
		pl.members[user.ID] = slices.DeleteFunc(slices.Clone(current), func(t p.TeamID) bool { return t == pl.TeamID })
		pl.state.External = slices.DeleteFunc(pl.state.External, matches)
	case "member.reject":
		if !pending {
			return httperror.NotFound("Pending membership not found", nil)
		}
	}
	pl.state.Pending = slices.DeleteFunc(slices.Clone(pl.state.Pending), matches)
	if pl.Action != "member.reject" {
		for _, d := range pl.Domains {
			if d.Assignments[pl.TeamID] != 0 || d.Selections[user.ID].TeamID == pl.TeamID {
				pl.touch(d)
			}
		}
		return pl.membershipImpact(tx, user)
	}
	return nil
}

// Log only the affected settings. Never persist tokens or a copy of the
// inventory, which can include unrelated users and Docker credentials.
func (pl *plan) summary(after bool) string {
	var lines []string
	if strings.HasPrefix(pl.Action, "member.") {
		present := slices.Contains(pl.oldMembers[pl.UserID], pl.TeamID)
		if after {
			present = slices.Contains(pl.members[pl.UserID], pl.TeamID)
		}
		lines = append(lines, fmt.Sprintf("user %d, group %d, member %t", pl.UserID, pl.TeamID, present))
	}
	for _, id := range slices.Sorted(maps.Keys(pl.old)) {
		d := pl.old[id]
		if after {
			if pl.Action == "discard" {
				return fmt.Sprintf("environment %d, legacy", id)
			}
			d = *pl.state.Domains[id]
		}
		entry := fmt.Sprintf("environment %d, %s, aliases %v", id, d.Mode, d.Endpoints)
		switch pl.Action {
		case "assign":
			for _, team := range slices.Sorted(maps.Keys(d.Assignments)) {
				entry += fmt.Sprintf(", group %d → role %d", team, d.Assignments[team])
			}
		case "role.create", "role.update", "role.delete":
			role := pl.RoleID
			if pl.Role != nil {
				role = pl.Role.ID
			}
			if pl.Action == "role.create" && after {
				role = d.Roles[len(d.Roles)-1].ID
			}
			if i := roleIndex(&d, role); i >= 0 {
				r := d.Roles[i]
				entry += fmt.Sprintf(", role %d %q v%d, enabled %t, scope %s (%d), actions %v", r.ID, r.Name, r.Version, r.Enabled, r.Scope, len(r.Resources), r.Permissions)
			}
		case "select":
			entry += fmt.Sprintf(", user %d, source group %d", pl.UserID, d.Selections[pl.UserID].TeamID)
		}
		lines = append(lines, entry)
	}
	if after {
		for _, sel := range pl.change.Selections {
			lines = append(lines, fmt.Sprintf("environment %d, user %d, source group %d", sel.EndpointID, sel.UserID, sel.TeamID))
		}
	}
	s := strings.Join(lines, "; ")
	if len(s) > 4096 {
		s = strings.ToValidUTF8(s[:4096], "") + "…"
	}
	return s
}

func (pl *plan) save(tx dataservices.DataStoreTx, actor p.UserID) error {
	switch pl.Action {
	case "member.add":
		if err := tx.TeamMembership().Create(&p.TeamMembership{UserID: pl.UserID, TeamID: pl.TeamID, Role: p.TeamMember}); err != nil {
			return err
		}
	case "member.remove":
		if err := tx.TeamMembership().DeleteTeamMembershipByTeamIDAndUserID(pl.TeamID, pl.UserID); err != nil {
			return err
		}
	}
	s := pl.state
	s.Revision++
	event := p.AccessEvent{At: time.Now().Unix(), ActorID: actor, Revision: s.Revision, Action: pl.Action, Reason: pl.Reason, EndpointID: pl.EndpointID, Before: pl.summary(false), After: pl.summary(true)}
	s.History = append(s.History, event)
	if len(s.History) > 500 {
		s.History = s.History[len(s.History)-500:]
	}
	return authorization.SaveAccessState(tx, s)
}
