package authorization_test

import (
	"slices"
	"testing"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/datastore"
	auth "github.com/portainer/portainer/pkg/authorization"
	"github.com/stretchr/testify/require"
)

func testDomain() *p.AccessDomain {
	return &p.AccessDomain{ID: 1, Mode: "enforced", DaemonID: "docker-A", Endpoints: []p.EndpointID{1, 2},
		Roles: []p.AccessRole{
			{ID: 1, Name: "Viewer", Version: 1, Enabled: true, Permissions: []string{"environment.view", "containers.view"}, Scope: "all"},
			{ID: 2, Name: "Operations", Version: 1, Enabled: true, Permissions: []string{"environment.view", "containers.view", "containers.restart"}, Scope: "selected"}},
		Assignments: map[p.TeamID]int{1: 1, 2: 1, 3: 2},
		Selections:  map[p.UserID]p.AccessSelection{}}
}

func TestOneEffectiveRolePerDaemon(t *testing.T) {
	d := testDomain()
	check := func(teams []p.TeamID, id int, reason string) {
		t.Helper()
		role, decision := auth.ResolveAccess(d, 42, teams)
		require.Equal(t, reason, decision.Reason)
		if id == 0 {
			require.Nil(t, role)
			require.NotEqual(t, "allowed", decision.Status)
		} else {
			require.Equal(t, id, role.ID)
			require.Equal(t, "allowed", decision.Status)
		}
	}
	check(nil, 0, "unassigned")
	check([]p.TeamID{2, 1, 2}, 1, "inherited")
	check([]p.TeamID{3, 2}, 0, "conflict")
	d.Selections[42] = p.AccessSelection{TeamID: 2, RoleID: 1}
	check([]p.TeamID{2, 3}, 1, "selected")
	check([]p.TeamID{3}, 0, "pending")
	d.Assignments[2] = 2
	check([]p.TeamID{2, 3}, 0, "pending")
	d.Assignments[2] = 1
	d.Roles[0].Enabled = false
	check([]p.TeamID{2, 3}, 0, "disabled")
}

func TestResourceSpecificityAndExplicitEmpty(t *testing.T) {
	d := testDomain()
	r := &d.Roles[1]
	r.Resources = []p.AccessResource{
		{Kind: "stack", ID: "12", EndpointID: 1},
		{Kind: "service", ID: "12", EndpointID: 1, Service: "db", Permissions: []string{"containers.view"}},
		{Kind: "container", ID: "blocked", Permissions: []string{}},
	}
	require.NoError(t, auth.ValidateAccessRole(*r))
	target := p.AccessResource{Kind: "container", EndpointID: 1, ID: "id", StackID: 12, Service: "api"}
	check := func(op, want string) {
		t.Helper()
		require.Equal(t, want, auth.DecideAccess(d, 42, []p.TeamID{3}, op, target).Status)
	}
	check("containers.restart", "allowed")
	target.Service = "db"
	check("containers.view", "allowed")
	check("containers.restart", "denied")
	target.ID = "blocked"
	check("containers.view", "denied")
	target.ID = "id"
	target.EndpointID = 2
	check("containers.view", "denied")
	target.StackID = 0
	check("containers.restart", "denied")
	r.Scope = "all"
	check("containers.view", "allowed")
	check("containers.exec", "denied")
	check("rbac.manage", "denied")
	r.Resources[0].Permissions = []string{"containers.exec"}
	require.Error(t, auth.ValidateAccessRole(*r))
}

func TestAccessTemplatesAndDependencies(t *testing.T) {
	for _, r := range auth.AccessTemplates() {
		require.NoError(t, auth.ValidateAccessRole(r), r.Name)
	}
	r := testDomain().Roles[0]
	r.Name = "Portainer  Administrator"
	require.Error(t, auth.ValidateAccessRole(r))
	r.Name = "Test"
	for _, invalid := range []string{"containers.missing", "host.manage", "secrets.manage", "volumes.upload", "config.apply", "archive.search", "git.approve", "credentials.use", "environment.view"} {
		r.Permissions = []string{"environment.view", invalid}
		require.Error(t, auth.ValidateAccessRole(r), invalid)
	}
}

func TestExternalMembershipAndIdentityLifecycle(t *testing.T) {
	_, db := datastore.MustNewTestStore(t, true, false)
	d := testDomain()
	state := &p.AccessState{Revision: 1, Domains: map[p.EndpointID]*p.AccessDomain{1: d}}
	write := func() {
		t.Helper()
		require.NoError(t, db.UpdateTx(func(tx dataservices.DataStoreTx) error { return auth.SaveAccessState(tx, state) }))
	}
	changeDaemon := func(ep p.EndpointID, name string) {
		t.Helper()
		s := &p.Snapshot{EndpointID: ep, Docker: &p.DockerSnapshot{}}
		s.Docker.SnapshotRaw.Info.OSType = "linux"
		s.Docker.SnapshotRaw.Info.ID = name
		require.NoError(t, db.Snapshot().Update(ep, s))
	}
	for _, ep := range []p.EndpointID{1, 2, 3} {
		changeDaemon(ep, d.DaemonID)
	}
	for _, id := range []p.TeamID{1, 4} {
		require.NoError(t, db.Team().Update(id, &p.Team{ID: id}))
	}
	write()
	sync := func(ids ...p.TeamID) {
		t.Helper()
		require.NoError(t, db.UpdateTx(func(tx dataservices.DataStoreTx) error { return auth.SyncAccessMemberships(tx, 42, "ldap", ids) }))
		var err error
		state, err = auth.ReadAccessState(db)
		require.NoError(t, err)
	}
	check := func(ep p.EndpointID, status string) {
		t.Helper()
		decision, enforced, err := auth.CheckAccess(db, 42, ep, "containers.view", p.AccessResource{Kind: "container", ID: "id"})
		require.NoError(t, err)
		require.True(t, enforced)
		require.Equal(t, status, decision.Status)
	}
	sync(1, 4)
	sync(1, 4)
	require.Len(t, state.Pending, 1)
	check(1, "denied")
	state.External = slices.Clone(state.Pending)
	state.Pending = nil
	require.NoError(t, db.TeamMembership().Create(&p.TeamMembership{UserID: 42, TeamID: 1}))
	write()
	check(1, "allowed")
	check(2, "allowed")
	check(3, "denied")
	changeDaemon(2, "docker-B")
	check(2, "denied")
	require.NoError(t, db.Snapshot().Delete(1))
	check(1, "denied")
	changeDaemon(1, "docker-A")
	sync(4)
	check(1, "blocked")
	ms, err := db.TeamMembership().TeamMembershipsByUserID(42)
	require.NoError(t, err)
	require.Equal(t, []p.TeamID{4}, auth.TeamIDs(ms))
	require.Empty(t, state.External)
	delete(state.Domains, 1)
	write()
	require.Error(t, db.Role().ReadAccessRecord("domain-1", new(p.AccessDomain)))
}
