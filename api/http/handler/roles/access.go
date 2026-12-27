package roles

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/pkg/authorization"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

// Explicit projections keep secrets, authentication settings, Docker snapshots
// and webhook tokens out of the matrix, previews and audit records.
type environment struct {
	ID, DomainID   p.EndpointID
	GroupID        p.EndpointGroupID
	Name, DaemonID string
}
type account struct {
	ID    p.UserID
	Name  string
	Admin bool
}
type group struct {
	ID   p.TeamID
	Name string
}
type workload struct {
	ID         p.StackID
	Name       string
	EndpointID p.EndpointID
}

type matrix struct {
	Revision                   int
	Domains                    []*p.AccessDomain
	Pending, Members, External []p.AccessMember
	Environments               []environment
	Users                      []account
	Teams                      []group
	Stacks                     []workload
	Features                   []p.AccessFeature
	Templates                  []p.AccessRole
	Decisions                  map[p.EndpointID]map[p.UserID]p.AccessDecision
}

type inventory struct {
	*matrix
	state     *p.AccessState
	endpoints map[p.EndpointID]p.Endpoint
	groups    map[p.EndpointGroupID]p.EndpointGroup
	teams     map[p.TeamID]bool
	users     map[p.UserID]account
	members   map[p.UserID][]p.TeamID
	stacks    map[p.StackID]p.Stack
}

func readInventory(tx dataservices.DataStoreTx) (*inventory, error) {
	state, err := authorization.ReadAccessState(tx)
	if err != nil {
		return nil, err
	}
	if state.Domains == nil {
		state.Domains = map[p.EndpointID]*p.AccessDomain{}
	}
	in := &inventory{
		matrix: &matrix{Revision: state.Revision, Pending: state.Pending, External: state.External},
		state:  state, endpoints: map[p.EndpointID]p.Endpoint{}, groups: map[p.EndpointGroupID]p.EndpointGroup{},
		teams: map[p.TeamID]bool{}, users: map[p.UserID]account{}, members: map[p.UserID][]p.TeamID{},
		stacks: map[p.StackID]p.Stack{},
	}
	for _, id := range slices.Sorted(maps.Keys(state.Domains)) {
		in.Domains = append(in.Domains, state.Domains[id])
	}
	eps, err := tx.Endpoint().ReadAll()
	if err != nil {
		return nil, err
	}
	primary := map[string]p.EndpointID{}
	for _, d := range in.Domains {
		if d.DaemonID != "" {
			primary[d.DaemonID] = d.ID
		}
	}
	for _, ep := range eps {
		in.endpoints[ep.ID] = ep
		if !authorization.SupportsStandaloneRoles(&ep) {
			continue
		}
		daemon, err := authorization.AccessDaemonID(tx, ep.ID)
		if err != nil {
			return nil, err
		}
		id := ep.ID
		if d := authorization.DomainFor(state, ep.ID); d != nil {
			id = d.ID
		} else if daemon != "" {
			if primary[daemon] == 0 {
				primary[daemon] = id
			}
			id = primary[daemon]
		}
		in.Environments = append(in.Environments, environment{ID: ep.ID, DomainID: id, GroupID: ep.GroupID, Name: ep.Name, DaemonID: daemon})
	}
	groups, err := tx.EndpointGroup().ReadAll()
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		in.groups[g.ID] = g
	}
	users, err := tx.User().ReadAll()
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		a := account{u.ID, u.Username, u.Role == p.AdministratorRole}
		in.Users = append(in.Users, a)
		in.users[u.ID] = a
	}
	teams, err := tx.Team().ReadAll()
	if err != nil {
		return nil, err
	}
	for _, g := range teams {
		in.Teams = append(in.Teams, group{g.ID, g.Name})
		in.teams[g.ID] = true
	}
	members, err := tx.TeamMembership().ReadAll()
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		in.Members = append(in.Members, p.AccessMember{UserID: m.UserID, TeamID: m.TeamID})
		in.members[m.UserID] = append(in.members[m.UserID], m.TeamID)
	}
	stacks, err := tx.Stack().ReadAll()
	if err != nil {
		return nil, err
	}
	for _, s := range stacks {
		if ep, exists := in.endpoints[s.EndpointID]; !exists || !authorization.SupportsStandaloneRoles(&ep) {
			continue
		}
		in.stacks[s.ID] = s
		in.Stacks = append(in.Stacks, workload{s.ID, s.Name, s.EndpointID})
	}
	return in, nil
}

func (in *inventory) domain(id p.EndpointID) (*p.AccessDomain, error) {
	i := slices.IndexFunc(in.Environments, func(e environment) bool { return e.ID == id })
	if i < 0 {
		return nil, httperror.NotFound("Docker environment not found", nil)
	}
	ep := in.Environments[i]
	if d := in.state.Domains[ep.DomainID]; d != nil {
		return d, nil
	}
	d := &p.AccessDomain{ID: ep.DomainID, DaemonID: ep.DaemonID, Mode: "legacy"}
	for _, e := range in.Environments {
		if e.DomainID == ep.DomainID {
			d.Endpoints = append(d.Endpoints, e.ID)
		}
	}
	return d, nil
}

// @id RoleAssignments
// @summary Read the group and environment access matrix
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @success 200 {object} matrix
// @router /roles/assignments [get]
func (h *Handler) assignments(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	var result *matrix
	err := h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		in, err := readInventory(tx)
		if err != nil {
			return err
		}
		result = in.matrix
		result.Features = authorization.AccessFeatures()
		result.Templates = authorization.AccessTemplates()
		result.Decisions = map[p.EndpointID]map[p.UserID]p.AccessDecision{}
		for _, d := range in.Domains {
			row := map[p.UserID]p.AccessDecision{}
			for _, a := range in.Users {
				if a.Admin {
					continue
				}
				_, decision := authorization.ResolveAccess(d, a.ID, in.members[a.ID])
				decision.Revision = result.Revision
				if decision.Reason != "unassigned" {
					row[a.ID] = decision
				}
			}
			result.Decisions[d.ID] = row
		}
		return nil
	})
	if err != nil {
		return response.TxErrorResponse(err)
	}
	return response.JSON(w, result)
}

// @id RoleEnvironment
// @summary Read the access domain of an environment
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param id path int true "Environment identifier"
// @success 200 {object} p.AccessDomain
// @router /roles/environments/{id} [get]
func (h *Handler) environment(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	id, err := request.RetrieveNumericRouteVariableValue(r, "id")
	if err != nil {
		return httperror.BadRequest("Invalid environment ID", err)
	}
	var d *p.AccessDomain
	err = h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		in, err := readInventory(tx)
		if err != nil {
			return err
		}
		d, err = in.domain(p.EndpointID(id))
		return err
	})
	if err != nil {
		return response.TxErrorResponse(err)
	}
	return response.JSON(w, d)
}

// @id RoleHistory
// @summary Read the latest access change records
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @success 200 {array} p.AccessEvent
// @router /roles/history [get]
func (h *Handler) history(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	var events []p.AccessEvent
	err := h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		state, err := authorization.ReadAccessState(tx)
		if err == nil {
			events = state.History
		}
		return err
	})
	if err != nil {
		return response.TxErrorResponse(err)
	}
	slices.Reverse(events)
	return response.JSON(w, events)
}

func decode(w http.ResponseWriter, r *http.Request, payload any) *httperror.HandlerError {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(payload); err != nil {
		return httperror.BadRequest("Invalid request body", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return httperror.BadRequest("Expected one JSON object", nil)
	}
	return nil
}

type legacyGrant struct {
	EndpointID p.EndpointID
	Role       string
	Explicit   bool
}

func (in *inventory) legacy(id p.EndpointID, user p.UserID, teams []p.TeamID) *authorization.StandaloneAccess {
	ep := in.endpoints[id]
	input := authorization.ResolverInput{User: &p.User{ID: user}, Endpoint: &ep, EndpointGroup: in.groups[ep.GroupID]}
	for _, t := range teams {
		input.UserMemberships = append(input.UserMemberships, p.TeamMembership{UserID: user, TeamID: t})
	}
	return authorization.ResolveStandaloneAccess(input)
}

type checkRequest struct {
	EndpointID p.EndpointID
	UserID     p.UserID
	Action     string
	Target     p.AccessResource
}
type checkResponse struct {
	Mode     string
	Decision p.AccessDecision
	Legacy   []legacyGrant
}

// @id RoleCheck
// @summary Evaluate an action for a user in an access domain
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param body body checkRequest true "Request"
// @success 200 {object} checkResponse
// @router /roles/check [post]
func (h *Handler) check(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	var q checkRequest
	if err := decode(w, r, &q); err != nil {
		return err
	}
	if !slices.ContainsFunc(authorization.AccessFeatures(), func(f p.AccessFeature) bool { return f.ID == q.Action }) {
		return httperror.BadRequest("Unknown action", nil)
	}
	var result checkResponse
	err := h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		in, err := readInventory(tx)
		if err != nil {
			return err
		}
		d, err := in.domain(q.EndpointID)
		if err != nil {
			return err
		}
		user, ok := in.users[q.UserID]
		if !ok {
			return httperror.NotFound("User not found", nil)
		}
		if !in.validTarget(d, q) {
			return httperror.BadRequest("Choose a resource in the selected environment matching the requested action", nil)
		}
		if !user.Admin && q.Target.Kind == "container" {
			q.Target, err = in.checkedContainer(tx, d, q)
			if err != nil {
				return err
			}
		}
		result.Mode = d.Mode
		for _, id := range d.Endpoints {
			grant := legacyGrant{EndpointID: id}
			if a := in.legacy(id, q.UserID, in.members[q.UserID]); a != nil {
				grant.Role, grant.Explicit = string(a.Role), a.Explicit
			}
			result.Legacy = append(result.Legacy, grant)
		}
		switch {
		case user.Admin:
			result.Decision = p.AccessDecision{Status: "allowed", Reason: "Portainer administrator"}
		case d.Mode == "enforced":
			result.Decision, _, err = authorization.CheckAccess(tx, q.UserID, q.EndpointID, q.Action, q.Target)
			if err != nil {
				return err
			}
		default:
			result.Decision = authorization.DecideAccess(d, q.UserID, in.members[q.UserID], q.Action, q.Target)
		}
		result.Decision.Revision = in.Revision
		return nil
	})
	if err != nil {
		return response.TxErrorResponse(err)
	}
	return response.JSON(w, result)
}

// Empty target checks the feature gate only. A concrete check must match the
// kind of object the runtime will authorize, never a different resource type.
func (in *inventory) validTarget(d *p.AccessDomain, q checkRequest) bool {
	t := q.Target
	if t.Kind == "" {
		return t.ID == "" && t.EndpointID == 0 && t.Service == ""
	}
	if t.ID == "" || t.EndpointID != 0 && !slices.Contains(d.Endpoints, t.EndpointID) {
		return false
	}
	group, _, _ := strings.Cut(q.Action, ".")
	switch t.Kind {
	case "stack", "service":
		id, err := strconv.Atoi(t.ID)
		if err != nil || id <= 0 || strconv.Itoa(id) != t.ID || t.EndpointID == 0 || in.stacks[p.StackID(id)].EndpointID != t.EndpointID {
			return false
		}
		if t.Kind == "service" {
			return group == "containers" && t.Service != ""
		}
		return t.Service == "" && slices.Contains([]string{"stacks", "git", "config", "vector", "archive", "traffic", "vault", "containers"}, group)
	case "container", "volume", "network", "image":
		return t.Service == "" && group == t.Kind+"s"
	}
	return false
}

// Derive Compose inheritance using the same binding as the Docker proxy.
// An unknown or stale container can only match its exact ID, never a caller-
// supplied Compose name. No Docker network call runs in this transaction.
func (in *inventory) checkedContainer(tx dataservices.DataStoreTx, d *p.AccessDomain, q checkRequest) (p.AccessResource, error) {
	target := p.AccessResource{Kind: "container", ID: q.Target.ID}
	role, _ := authorization.ResolveAccess(d, q.UserID, in.members[q.UserID])
	if role == nil || !slices.ContainsFunc(role.Resources, func(r p.AccessResource) bool { return r.Kind == "stack" || r.Kind == "service" }) {
		return target, nil
	}
	snapshot, err := tx.Snapshot().Read(q.EndpointID)
	if tx.IsErrObjectNotFound(err) {
		return target, nil
	}
	if err != nil {
		return target, err
	}
	if snapshot == nil || snapshot.Docker == nil || snapshot.Docker.SnapshotRaw.Info.ID != d.DaemonID {
		return target, nil
	}
	for _, container := range snapshot.Docker.SnapshotRaw.Containers {
		if container.ID != target.ID {
			continue
		}
		scope, err := security.NewWorkloadScope(tx, &authorization.StandaloneAccess{Domain: d, CustomRole: role})
		if err != nil {
			return target, err
		}
		return scope.Container(target.ID, container.Labels), nil
	}
	return target, nil
}
