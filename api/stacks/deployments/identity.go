package deployments

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/portainer/portainer/pkg/authorization"
)

// IdentityOption is the complete user projection returned to the administrator.
type IdentityOption struct {
	ID       portainer.UserID
	Username string
}

var errIdentityDenied = errors.New("deployment identity is unavailable or no longer authorized for this stack")

// BindDeploymentIdentity delegates only the current Git deployment target. The
// saved binding is not a capability: execution must resolve the user afresh.
func BindDeploymentIdentity(store dataservices.DataStoreTx, stack *portainer.Stack, id portainer.UserID) (*portainer.DeploymentIdentity, error) {
	_, binding, err := resolveIdentity(store, stack, id)
	return binding, err
}

// ResolveDeploymentIdentity rechecks effective permissions and scope together.
// The caller must also compare DaemonID with live Docker info before deploying.
func ResolveDeploymentIdentity(store dataservices.DataStoreTx, stack *portainer.Stack) (*portainer.User, error) {
	if stack == nil || stack.DeploymentIdentity == nil || stack.DeploymentMode != runs.Automatic || stack.GitApprovalRequired || stack.GitReviewPolicy != nil {
		return nil, errIdentityDenied
	}
	user, binding, err := resolveIdentity(store, stack, stack.DeploymentIdentity.UserID)
	if err != nil {
		return nil, err
	}
	if *binding != *stack.DeploymentIdentity {
		return nil, errIdentityDenied
	}
	return user, nil
}

func resolveIdentity(store dataservices.DataStoreTx, stack *portainer.Stack, id portainer.UserID) (*portainer.User, *portainer.DeploymentIdentity, error) {
	var user *portainer.User
	var binding *portainer.DeploymentIdentity
	err := identityView(store, func(tx dataservices.DataStoreTx) error {
		scope, err := loadIdentityScope(tx, stack)
		if err != nil {
			return err
		}
		user, err = tx.User().Read(id)
		if err != nil {
			return err
		}
		memberships, err := tx.TeamMembership().TeamMembershipsByUserID(id)
		if err != nil {
			return err
		}
		binding, err = scope.bind(tx, user, memberships)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return user, binding, nil
}

func identityView(store dataservices.DataStoreTx, read func(dataservices.DataStoreTx) error) error {
	if db, ok := store.(dataservices.DataStore); ok {
		return db.ViewTx(read)
	}
	return read(store)
}

// DeploymentIdentityOptions shares the same authorization logic as binding
// and execution. Read role data, the workflow and team memberships once.
func DeploymentIdentityOptions(store dataservices.DataStoreTx, stack *portainer.Stack) ([]IdentityOption, error) {
	options := []IdentityOption{}
	err := identityView(store, func(tx dataservices.DataStoreTx) error {
		scope, err := loadIdentityScope(tx, stack)
		if errors.Is(err, errIdentityDenied) || dataservices.IsErrObjectNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		users, err := tx.User().UsersByRole(portainer.StandardUserRole)
		if err != nil {
			return err
		}
		memberships, err := tx.TeamMembership().ReadAll()
		if err != nil {
			return err
		}
		teams := make(map[portainer.UserID][]portainer.TeamMembership)
		for _, m := range memberships {
			teams[m.UserID] = append(teams[m.UserID], m)
		}
		for i := range users {
			u := &users[i]
			_, err := scope.bind(tx, u, teams[u.ID])
			if errors.Is(err, errIdentityDenied) || dataservices.IsErrObjectNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			options = append(options, IdentityOption{ID: u.ID, Username: u.Username})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(options, func(a, b IdentityOption) int { return strings.Compare(a.Username, b.Username) })
	return options, nil
}

type identityScope struct {
	stack    *portainer.Stack
	endpoint *portainer.Endpoint
	daemon   string
	file     portainer.ArtifactFile
	domain   *portainer.AccessDomain
	group    portainer.EndpointGroup
	standard *portainer.StandaloneRolePolicy
	control  *portainer.ResourceControl
}

func loadIdentityScope(tx dataservices.DataStoreTx, s *portainer.Stack) (*identityScope, error) {
	if s == nil || s.Type != portainer.DockerComposeStack || s.ID <= 0 || s.EndpointID <= 0 || s.WorkflowID <= 0 || s.FromAppTemplate || stackutils.IsRelativePathStack(s) {
		return nil, errIdentityDenied
	}
	ep, err := tx.Endpoint().Endpoint(s.EndpointID)
	if err != nil {
		return nil, err
	}
	if ep.Type != portainer.AgentOnDockerEnvironment && !(ep.Type == portainer.DockerEnvironment && strings.HasPrefix(ep.URL, "unix://")) {
		return nil, errIdentityDenied
	}
	daemon, err := authorization.AccessDaemonID(tx, ep.ID)
	if err != nil {
		return nil, err
	}
	if daemon == "" {
		return nil, errIdentityDenied
	}
	scope := &identityScope{stack: s, endpoint: ep, daemon: daemon}
	wf, err := tx.Workflow().Read(s.WorkflowID)
	if err != nil {
		return nil, err
	}
	// Git Compose stacks have one backing artifact file. Never pick a
	// different repository based on which source the user happens to see.
	for _, artifact := range wf.Artifacts {
		if artifact.StackID == s.ID {
			if scope.file.SourceID != 0 || len(artifact.Files) != 1 || artifact.Files[0].SourceID <= 0 {
				return nil, errIdentityDenied
			}
			scope.file = artifact.Files[0]
		}
	}
	if scope.file.SourceID == 0 || scope.file.Path != s.EntryPoint ||
		(s.Configuration != nil && s.Configuration.PendingRevision != "") {
		return nil, errIdentityDenied
	}
	for _, path := range stackutils.GetStackFilePaths(s, false) {
		if !filepath.IsLocal(path) {
			return nil, errIdentityDenied
		}
	}
	scope.control, err = tx.ResourceControl().ResourceControlByResourceIDAndType(stackutils.ResourceControlID(ep.ID, s.Name), portainer.StackResourceControl)
	if err != nil {
		return nil, err
	}
	domain, _, err := authorization.ReadAccessDomain(tx, ep.ID)
	if err != nil {
		return nil, err
	}
	if domain != nil && domain.Mode == "enforced" {
		if domain.DaemonID != daemon {
			return nil, errIdentityDenied
		}
		scope.domain = domain
		return scope, nil
	}

	if !ep.SecuritySettings.AllowStackManagementForRegularUsers {
		return nil, errIdentityDenied
	}
	if scope.control == nil || scope.control.StackPolicy == nil {
		protected, err := security.EndpointHasStackPolicies(tx, ep.ID)
		if err != nil {
			return nil, err
		}
		if protected {
			return nil, errIdentityDenied
		}
	}
	if ep.GroupID != 0 {
		group, err := tx.EndpointGroup().Read(ep.GroupID)
		if err != nil {
			return nil, err
		}
		scope.group = *group
	}
	scope.standard, err = authorization.ReadStandalonePolicy(tx, portainer.StandaloneStandard)
	return scope, err
}

func (s *identityScope) bind(tx dataservices.DataStoreTx, user *portainer.User, memberships []portainer.TeamMembership) (*portainer.DeploymentIdentity, error) {
	if user.ID <= 0 || user.Role != portainer.StandardUserRole {
		return nil, errIdentityDenied
	}
	teams := authorization.TeamIDs(memberships)
	if s.control != nil && s.control.StackPolicy != nil && !authorization.UserCanPerformStackAction(user.ID, teams, s.control, portainer.StackDeploy) {
		return nil, errIdentityDenied
	}
	target := security.StackTarget(s.stack)
	var access *authorization.StandaloneAccess
	if s.domain != nil {
		role, decision := authorization.ResolveAccess(s.domain, user.ID, teams)
		access = &authorization.StandaloneAccess{Domain: s.domain, CustomRole: role, Decision: decision}
		if !access.Allows("stacks.view", target) || !access.Allows("stacks.deploy", target) || !access.Allows("git.deploy", target) {
			return nil, errIdentityDenied
		}
	} else {
		// Legacy operators cannot PUT git/redeploy and legacy environment
		// administrators must never confer their broader Docker privileges.
		legacy := authorization.ResolveStandaloneAccess(authorization.ResolverInput{
			User: user, Endpoint: s.endpoint, EndpointGroup: s.group, UserMemberships: memberships,
		})
		if legacy == nil || legacy.Role != portainer.StandaloneStandard ||
			(legacy.Explicit && !authorization.RoleFeatureAllowed(s.standard, legacy.Role, "stacks.view", "stacks.deploy")) ||
			!authorization.StandaloneResourceAccess(legacy, user.ID, teams, s.control) {
			return nil, errIdentityDenied
		}
	}
	src, err := tx.Source().Read(source.NewUserContext(user, memberships), s.file.SourceID)
	if errors.Is(err, source.ErrNotEnoughPermission) {
		return nil, errIdentityDenied
	}
	if err != nil {
		return nil, err
	}
	if src.Type != portainer.SourceTypeGit || src.Git == nil || src.Git.URL == "" {
		return nil, errIdentityDenied
	}
	var authScope []any
	if auth := src.Git.Authentication; auth != nil {
		if auth.GitCredentialID != 0 && (auth.GitCredentialID < 0 || auth.GitCredentialVersion == 0 ||
			(access != nil && !access.Allows("credentials.use", target))) {
			return nil, errIdentityDenied
		}
		authScope = []any{auth.GitCredentialID, auth.Username, auth.Provider, auth.AuthorizationType}
	}

	// A token rotation or a new commit does not change the delegation. Never
	// include secrets, source hashes, status, or mutable author fields.
	payload, err := json.Marshal([]any{
		user.ID, s.stack.ID, s.stack.Name, s.endpoint.ID, s.endpoint.Type, s.endpoint.URL, s.daemon, s.domain != nil,
		s.stack.WorkflowID, src.ID, src.Git.URL, src.Git.TLSSkipVerify, authScope,
		s.file.Ref, s.file.Path, s.stack.EntryPoint, slices.Concat(s.stack.AdditionalFiles),
	})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	return &portainer.DeploymentIdentity{UserID: user.ID, DaemonID: s.daemon, Binding: hex.EncodeToString(sum[:])}, nil
}
