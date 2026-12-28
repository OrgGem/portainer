package deployments

import (
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/gitops/credentials"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/stackutils"
	"github.com/portainer/portainer/pkg/authorization"

	"github.com/docker/docker/api/types/system"
	"github.com/stretchr/testify/require"
)

func setupDeploymentIdentity(t *testing.T, kind portainer.EndpointType) (dataservices.DataStore, *portainer.Stack, *portainer.User) {
	t.Helper()
	db, id := setupRedeployStore(t, portainer.DockerComposeStack, 71)
	s, err := db.Stack().Read(id)
	require.NoError(t, err)
	s.Name = "sample"
	s.Status = portainer.StackStatusActive
	s.EntryPoint = "compose.yaml"
	s.AutoUpdate = &portainer.AutoUpdateSettings{Webhook: "test"}
	s.DeploymentMode = runs.Automatic

	ep, err := db.Endpoint().Endpoint(s.EndpointID)
	require.NoError(t, err)
	ep.Type, ep.URL = kind, "unix:///var/run/docker.sock"
	if kind == portainer.AgentOnDockerEnvironment {
		ep.URL = "tcp://agent:9001"
	}
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	require.NoError(t, db.Snapshot().Create(&portainer.Snapshot{EndpointID: ep.ID, Docker: &portainer.DockerSnapshot{
		SnapshotRaw: portainer.DockerSnapshotRaw{Info: system.Info{ID: "identity-daemon", OSType: "linux"}},
	}}))
	user := &portainer.User{Username: "deploy-bot", Role: portainer.StandardUserRole}
	require.NoError(t, db.User().Create(user))
	require.NoError(t, db.TeamMembership().Create(&portainer.TeamMembership{UserID: user.ID, TeamID: 4, Role: portainer.TeamMember}))

	wf, err := db.Workflow().Read(s.WorkflowID)
	require.NoError(t, err)
	file := &wf.Artifacts[0].Files[0]
	file.Path, file.Ref = s.EntryPoint, "refs/heads/main"
	require.NoError(t, db.Workflow().Update(wf.ID, wf))
	src, err := db.Source().Read(adminUserContext, file.SourceID)
	require.NoError(t, err)
	src.Public, src.AdministratorsOnly, src.Interval = true, false, "5m"
	src.Git.URL = "https://github.com/team/app"
	require.NoError(t, db.Source().Update(adminUserContext, src.ID, src))

	role := portainer.AccessRole{ID: 3, Name: "Deployment", Scope: "selected", Enabled: true,
		Permissions: strings.Fields("environment.view stacks.view stacks.deploy git.view git.deploy"),
		Resources:   []portainer.AccessResource{security.StackTarget(s)}}
	d := &portainer.AccessDomain{ID: ep.ID, Endpoints: []portainer.EndpointID{ep.ID}, DaemonID: "identity-daemon", Mode: "enforced",
		Assignments: map[portainer.TeamID]int{4: role.ID}, Roles: []portainer.AccessRole{role}}
	require.NoError(t, db.UpdateTx(func(tx dataservices.DataStoreTx) error {
		return authorization.SaveAccessState(tx, &portainer.AccessState{Revision: 1, Domains: map[portainer.EndpointID]*portainer.AccessDomain{ep.ID: d}})
	}))
	s.DeploymentIdentity, err = BindDeploymentIdentity(db, s, user.ID)
	require.NoError(t, err)
	require.NoError(t, db.Stack().Update(id, s))
	return db, s, user
}

func TestDeploymentIdentityDelegation(t *testing.T) {
	for _, kind := range []portainer.EndpointType{portainer.DockerEnvironment, portainer.AgentOnDockerEnvironment} {
		t.Run(map[portainer.EndpointType]string{portainer.DockerEnvironment: "local", portainer.AgentOnDockerEnvironment: "agent"}[kind], func(t *testing.T) {
			db, s, bot := setupDeploymentIdentity(t, kind)
			opts, err := DeploymentIdentityOptions(db, s)
			require.NoError(t, err)
			require.Equal(t, []IdentityOption{{ID: bot.ID, Username: bot.Username}}, opts)
			user, err := ResolveDeploymentIdentity(db, s)
			require.NoError(t, err)
			require.Equal(t, bot.ID, user.ID)
			require.Equal(t, "identity-daemon", s.DeploymentIdentity.DaemonID)

			// The author is an administrator. It must never become the selected
			// identity, even after revocation of the regular user's membership.
			author, err := db.User().UserByUsername(s.UpdatedBy)
			require.NoError(t, err)
			_, err = BindDeploymentIdentity(db, s, author.ID)
			require.Error(t, err)
			require.NoError(t, db.TeamMembership().DeleteTeamMembershipByUserID(bot.ID))
			_, err = ResolveDeploymentIdentity(db, s)
			require.Error(t, err)
			opts, err = DeploymentIdentityOptions(db, s)
			require.NoError(t, err)
			require.Empty(t, opts)
		})
	}
}

func TestDeploymentIdentityEnforcedChecksExactStackAndPolicy(t *testing.T) {
	db, s, bot := setupDeploymentIdentity(t, portainer.DockerEnvironment)
	state, err := authorization.ReadAccessState(db)
	require.NoError(t, err)
	d := state.Domains[s.EndpointID]
	save := func() {
		t.Helper()
		state.Revision++
		require.NoError(t, db.UpdateTx(func(tx dataservices.DataStoreTx) error {
			return authorization.SaveAccessState(tx, state)
		}))
	}
	denied := func() {
		t.Helper()
		_, err := ResolveDeploymentIdentity(db, s)
		require.ErrorIs(t, err, errIdentityDenied)
	}
	role := &d.Roles[0]
	role.Resources[0].ID = "another-stack"
	save()
	denied()
	role.Resources[0] = security.StackTarget(s)
	role.Resources[0].Permissions = strings.Fields("stacks.view git.view stacks.deploy")
	save()
	denied()
	role.Resources[0].Permissions = nil
	role.Enabled = false
	save()
	denied()
	role.Enabled = true
	save()
	control := &portainer.ResourceControl{ResourceID: stackutils.ResourceControlID(s.EndpointID, s.Name), Type: portainer.StackResourceControl, AdministratorsOnly: true}
	require.NoError(t, db.ResourceControl().Create(control))
	_, err = ResolveDeploymentIdentity(db, s)
	require.NoError(t, err, "Enforced stack grants supersede legacy ownership")
	control.StackPolicy = &portainer.StackAccessPolicy{Grants: []portainer.StackAccessGrant{{UserID: bot.ID, Actions: []portainer.StackAction{portainer.StackView}}}}
	require.NoError(t, db.ResourceControl().Update(control.ID, control))
	denied()
	control.StackPolicy.Grants[0].Actions = append(control.StackPolicy.Grants[0].Actions, portainer.StackDeploy)
	require.NoError(t, db.ResourceControl().Update(control.ID, control))
	denied()
	control.Public, control.AdministratorsOnly = true, false
	require.NoError(t, db.ResourceControl().Update(control.ID, control))
	_, err = ResolveDeploymentIdentity(db, s)
	require.NoError(t, err)
	bot.Role = portainer.AdministratorRole
	require.NoError(t, db.User().Update(bot.ID, bot))
	denied()
}

func TestDeploymentIdentityPinsSourceAndTarget(t *testing.T) {
	db, s, bot := setupDeploymentIdentity(t, portainer.AgentOnDockerEnvironment)
	verify := func(want bool) {
		t.Helper()
		user, err := ResolveDeploymentIdentity(db, s)
		if want {
			require.NoError(t, err)
			require.Equal(t, bot.ID, user.ID)
		} else {
			require.Error(t, err)
			require.Nil(t, user)
		}
	}
	wf, err := db.Workflow().Read(s.WorkflowID)
	require.NoError(t, err)
	file := &wf.Artifacts[0].Files[0]
	file.Hash = "a-new-commit"
	require.NoError(t, db.Workflow().Update(wf.ID, wf))
	s.UpdatedBy = "different-editor"
	s.AdditionalFiles = []string{}
	verify(true)
	s.AdditionalFiles = []string{"override.yml"}
	verify(false)
	s.AdditionalFiles = []string{"../external.yml"}
	_, err = BindDeploymentIdentity(db, s, bot.ID)
	require.Error(t, err)
	s.AdditionalFiles = nil
	file.Ref = "refs/heads/another"
	require.NoError(t, db.Workflow().Update(wf.ID, wf))
	verify(false)
	file.Ref = "refs/heads/main"
	require.NoError(t, db.Workflow().Update(wf.ID, wf))
	verify(true)

	src, err := db.Source().Read(adminUserContext, file.SourceID)
	require.NoError(t, err)
	src.Git.URL = "https://github.com/team/another"
	require.NoError(t, db.Source().Update(adminUserContext, src.ID, src))
	verify(false)
	src.Git.URL = "https://github.com/team/app"
	src.Public = false
	require.NoError(t, db.Source().Update(adminUserContext, src.ID, src))
	verify(false)
	opts, err := DeploymentIdentityOptions(db, s)
	require.NoError(t, err)
	require.Empty(t, opts)
	src.AdministratorsOnly = false
	src.TeamAccesses = []portainer.TeamID{4}
	require.NoError(t, db.Source().Update(adminUserContext, src.ID, src))
	verify(true)

	ep, err := db.Endpoint().Endpoint(s.EndpointID)
	require.NoError(t, err)
	ep.URL = "tcp://other-agent:9001"
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	verify(false)
	require.NoError(t, db.Snapshot().Delete(ep.ID))
	opts, err = DeploymentIdentityOptions(db, s)
	require.NoError(t, err)
	require.Empty(t, opts)
	verify(false)
}

func TestDeploymentIdentityDoesNotFallBackToLegacy(t *testing.T) {
	db, s, bot := setupDeploymentIdentity(t, portainer.DockerEnvironment)
	ep, err := db.Endpoint().Endpoint(s.EndpointID)
	require.NoError(t, err)
	state, err := authorization.ReadAccessState(db)
	require.NoError(t, err)
	state.Domains[ep.ID].Mode = "comparison"
	require.NoError(t, db.UpdateTx(func(tx dataservices.DataStoreTx) error { return authorization.SaveAccessState(tx, state) }))
	ep.SecuritySettings.AllowStackManagementForRegularUsers = true
	ep.TeamAccessPolicies = portainer.TeamAccessPolicies{4: {StandaloneRole: portainer.StandaloneStandard}}
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	_, err = BindDeploymentIdentity(db, s, bot.ID)
	require.Error(t, err, "regular users require stack ownership")
	control := &portainer.ResourceControl{ResourceID: stackutils.ResourceControlID(s.EndpointID, s.Name), Type: portainer.StackResourceControl, Public: true}
	require.NoError(t, db.ResourceControl().Create(control))
	_, err = ResolveDeploymentIdentity(db, s)
	require.Error(t, err, "switching the RBAC mode invalidates the delegation")
	s.DeploymentIdentity, err = BindDeploymentIdentity(db, s, bot.ID)
	require.NoError(t, err)
	_, err = ResolveDeploymentIdentity(db, s)
	require.NoError(t, err)
	for _, role := range []portainer.StandaloneRole{portainer.StandaloneEnvironmentAdmin, portainer.StandaloneOperator, portainer.StandaloneReadOnly} {
		ep.TeamAccessPolicies[4] = portainer.AccessPolicy{StandaloneRole: role}
		require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
		_, err = ResolveDeploymentIdentity(db, s)
		require.Error(t, err, "%s cannot be used for delegated Git updates", role)
	}
}

func TestDeploymentIdentitySavedCredential(t *testing.T) {
	db, s, bot := setupDeploymentIdentity(t, portainer.DockerEnvironment)
	credential := &credentials.Credential{Name: "GitHub", ServerURL: "https://github.com", Provider: "github", Username: "reader"}
	save := func(token string) {
		t.Helper()
		require.NoError(t, db.Connection().UpdateTx(func(tx portainer.Transaction) error {
			return credentials.New(db.Connection()).Save(tx, credential, token)
		}))
	}
	save("test-initial-token")
	wf, err := db.Workflow().Read(s.WorkflowID)
	require.NoError(t, err)
	src, err := db.Source().Read(adminUserContext, wf.Artifacts[0].Files[0].SourceID)
	require.NoError(t, err)
	src.Git.Authentication = &gittypes.GitAuthentication{GitCredentialID: credential.ID}
	require.NoError(t, db.Source().Update(adminUserContext, src.ID, src))
	opts, err := DeploymentIdentityOptions(db, s)
	require.NoError(t, err)
	require.Empty(t, opts, "Enforced requires credentials.use in addition to Git source access")
	state, err := authorization.ReadAccessState(db)
	require.NoError(t, err)
	role := &state.Domains[s.EndpointID].Roles[0]
	role.Permissions = append(role.Permissions, "credentials.use")
	require.NoError(t, db.UpdateTx(func(tx dataservices.DataStoreTx) error { return authorization.SaveAccessState(tx, state) }))
	_, err = ResolveDeploymentIdentity(db, s)
	require.ErrorIs(t, err, errIdentityDenied, "changing credentials requires a fresh delegation")
	s.DeploymentIdentity, err = BindDeploymentIdentity(db, s, bot.ID)
	require.NoError(t, err)
	save("test-rotated-token")
	_, err = ResolveDeploymentIdentity(db, s)
	require.NoError(t, err, "rotating a PAT on the same credential does not invalidate the scope")
}
