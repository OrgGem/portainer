package traffic

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/stacks/stackconfig"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/portainer/portainer/pkg/authorization"
)

// A proposal is a request for one new route, never a replacement gateway draft.
type Proposal struct {
	ID, Commit string
	Author     portainer.UserID
	StackID    portainer.StackID
	Created    int64
	Base       int
	Route      Route
}
type Suggestion struct {
	Service, Host, Path string
	Port                int
}
type ProposalForm struct {
	Services []string
	Pending  []Proposal
}
type AuditEvent struct {
	At                        int64
	Actor                     int
	Action, Operation, Result string
	Revision                  int
}

func record(s *State, actor int, action, op, result string) {
	s.Audit = append([]AuditEvent{{At: time.Now().Unix(), Actor: actor, Action: action, Operation: op, Result: result, Revision: s.Applied.Number}}, s.Audit...)
	if len(s.Audit) > 100 {
		s.Audit = s.Audit[:100]
	}
}

func mayPropose(ds dataservices.DataStore, ep *portainer.Endpoint, stack *portainer.Stack, author portainer.UserID) bool {
	if stack.EndpointID != ep.ID || stack.Type != portainer.DockerComposeStack || stack.Status != portainer.StackStatusActive {
		return false
	}
	user, err := ds.User().Read(author)
	if err != nil || user.Role != portainer.StandardUserRole {
		return false
	}
	access, err := authorization.StandaloneAccessForUser(ds, author, ep)
	if err != nil || access == nil || !authorization.StandaloneStackActionAllowed(access.Role, portainer.StackEdit) {
		return false
	}
	if access.Explicit {
		policy, err := authorization.ReadStandalonePolicy(ds, access.Role)
		if err != nil || !authorization.RoleFeatureAllowed(policy, access.Role, "stacks.view", "stacks.edit", "stacks.deploy") {
			return false
		}
	}
	if access.EnvironmentAdmin() {
		return true
	}
	if !ep.SecuritySettings.AllowStackManagementForRegularUsers {
		return false
	}
	rc, err := ds.ResourceControl().ResourceControlByResourceIDAndType(stackutils.ResourceControlID(ep.ID, stack.Name), portainer.StackResourceControl)
	if err != nil || rc == nil || rc.Public || rc.AdministratorsOnly {
		return false
	}
	memberships, err := ds.TeamMembership().TeamMembershipsByUserID(author)
	if err != nil {
		return false
	}
	teams := authorization.TeamIDs(memberships)
	return authorization.UserCanPerformStackAction(author, teams, rc, portainer.StackEdit) && authorization.UserCanPerformStackAction(author, teams, rc, portainer.StackDeploy)
}
func commitOf(stack *portainer.Stack) string {
	if stack.CurrentDeploymentInfo != nil {
		return stack.CurrentDeploymentInfo.ConfigHash
	}
	return ""
}
func Propose(ds dataservices.DataStore, ep *portainer.Endpoint, id portainer.StackID, author portainer.UserID, change *Suggestion) (ProposalForm, error) {
	unlock := Lock(ep.ID)
	defer unlock()
	var result ProposalForm
	stack, err := ds.Stack().Read(id)
	if err != nil || !mayPropose(ds, ep, stack, author) {
		return result, errors.New("stack edit and deploy access required")
	}
	s, err := load(ds.Connection(), ep.ID)
	if err != nil || s.Pair.Token == "" {
		return result, errors.New("gateway unavailable")
	}
	if s.Pair.EffectiveNetworkMode() == NetworkModeHost {
		return result, errors.New("gateway runs in host network mode; configure Inbound/Outbound proxy rules instead of Compose ingress proposals")
	}
	result.Services, err = stackconfig.Services(stack)
	if err != nil {
		return result, errors.New("cannot read Compose services")
	}
	if change != nil {
		if s.Pending != nil || len(s.Proposals) >= 32 || !slices.Contains(result.Services, change.Service) || stack.GitConfig != nil && commitOf(stack) == "" {
			return result, errors.New("check service, deployed commit and pending proposals")
		}
		r := Route{Source: fmt.Sprintf("%d/%d/%s", id, stack.CreationDate, change.Service), Host: strings.ToLower(change.Host), Path: change.Path, Port: change.Port, Window: 10, Balance: "roundrobin", Timeout: 30}
		if err = validate([]Route{r}); err != nil {
			return result, err
		}
		if slices.ContainsFunc(s.Proposals, func(p Proposal) bool { return p.StackID == id && p.Author == author }) {
			return result, errors.New("an administrator must review your pending proposal first")
		}
		p := Proposal{ID: uuid.NewString(), Commit: commitOf(stack), Author: author, StackID: id, Created: time.Now().Unix(), Base: s.Applied.Number, Route: r}
		s.Proposals = append(s.Proposals, p)
		s.Generation++
		record(&s, int(author), "propose", p.ID, "Awaiting review")
		if err = (engine{ds: ds, ep: ep}).store(&s, false); err != nil {
			return result, err
		}
	}
	for _, p := range s.Proposals {
		if p.StackID == id && p.Author == author {
			result.Pending = append(result.Pending, p)
		}
	}
	return result, nil
}

func (e engine) review(s State, id string, actor int) ([]Route, error) {
	i := slices.IndexFunc(s.Proposals, func(p Proposal) bool { return p.ID == id })
	if i < 0 {
		return nil, errors.New("proposal unavailable")
	}
	p := s.Proposals[i]
	stack, err := e.ds.Stack().Read(p.StackID)
	if err != nil || int(p.Author) == actor || s.Applied.Number != p.Base || !mayPropose(e.ds, e.ep, stack, p.Author) || p.Commit != commitOf(stack) || stackPart(p.Route.Source) != fmt.Sprintf("%d/%d", stack.ID, stack.CreationDate) {
		return nil, errors.New("the proposal, permissions or deployment changed, request a new proposal")
	}
	services, err := stackconfig.Services(stack)
	if err != nil || !slices.Contains(services, strings.TrimPrefix(p.Route.Source, stackPart(p.Route.Source)+"/")) {
		return nil, errors.New("proposed service unavailable")
	}
	next := slices.Clone(s.Applied.Routes)
	r := p.Route
	for _, existing := range next {
		if !existing.Disabled && existing.Host == r.Host {
			r.Certificate = existing.Certificate
			r.Redirect = existing.Redirect
		}
	}
	for _, existing := range s.Applied.Proxies {
		if !existing.Disabled && existing.Kind == ProxyKindHTTPShared && strings.EqualFold(existing.Host, r.Host) {
			r.Certificate = existing.Certificate
			r.Redirect = existing.Redirect
		}
	}
	next = append(next, r)
	return next, validate(next)
}
