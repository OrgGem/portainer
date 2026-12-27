package security

import (
	"net/http/httptest"
	"testing"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/stretchr/testify/require"
)

func TestEnforcedListingAndEndpointGateAgree(t *testing.T) {
	_, db := datastore.MustNewTestStore(t, true, false)
	user := p.User{ID: 2, Role: p.StandardUserRole}
	require.NoError(t, db.User().Update(user.ID, &user))
	group := p.EndpointGroup{ID: 1}
	require.NoError(t, db.EndpointGroup().Update(group.ID, &group))
	ep := p.Endpoint{ID: 1, Type: p.DockerEnvironment, GroupID: 1}
	require.NoError(t, db.Endpoint().Create(&ep))
	s := &p.Snapshot{EndpointID: 1, Docker: &p.DockerSnapshot{}}
	s.Docker.SnapshotRaw.Info.ID = "docker"
	s.Docker.SnapshotRaw.Info.OSType = "linux"
	require.NoError(t, db.Snapshot().Create(s))
	require.NoError(t, db.TeamMembership().Create(&p.TeamMembership{UserID: user.ID, TeamID: 4}))
	d := &p.AccessDomain{ID: 1, Endpoints: []p.EndpointID{1}, DaemonID: "docker", Mode: "comparison", Assignments: map[p.TeamID]int{4: 7}, Roles: []p.AccessRole{{ID: 7, Name: "Viewer", Enabled: true, Scope: "all", Permissions: []string{"environment.view"}}}}
	save := func() {
		require.NoError(t, db.UpdateTx(func(tx dataservices.DataStoreTx) error {
			return authorization.SaveAccessState(tx, &p.AccessState{Domains: map[p.EndpointID]*p.AccessDomain{1: d}})
		}))
	}
	b := RequestBouncer{dataStore: db}
	visible := func() bool {
		ctx, err := newRestrictedContextRequest(db, user.ID, user.Role)
		require.NoError(t, err)
		return len(FilterEndpoints([]p.Endpoint{ep}, []p.EndpointGroup{group}, ctx)) == 1
	}
	gate := func(method, path string) error {
		r := httptest.NewRequest(method, path, nil)
		r = r.WithContext(StoreTokenData(r, &p.TokenData{ID: user.ID, Role: user.Role}))
		return b.AuthorizedEndpointOperation(r, &ep)
	}
	save()
	require.False(t, visible())
	require.Error(t, gate("GET", "/endpoints/1"))
	d.Mode = "enforced"
	save()
	require.True(t, visible())
	scoped, err := UserHasStandaloneRole(db, user.ID)
	require.NoError(t, err)
	require.True(t, scoped)
	require.NoError(t, gate("GET", "/endpoints/1"))
	require.Error(t, gate("GET", "/endpoints/1/metrics"))
	require.Error(t, gate("GET", "/endpoints/1/topology"))
	require.Error(t, gate("PUT", "/endpoints/1"))
	require.Error(t, gate("GET", "/endpoints/1/docker/containers/json"))
	ep.UserAccessPolicies = p.UserAccessPolicies{2: {RoleID: 1, StandaloneRole: p.StandaloneEnvironmentAdmin}}
	delete(d.Assignments, 4)
	save()
	scoped, err = UserHasStandaloneRole(db, user.ID)
	require.NoError(t, err)
	require.False(t, scoped)
	require.False(t, visible())
	require.Error(t, gate("GET", "/endpoints/1"))
	d.Mode = "comparison"
	save()
	require.True(t, visible())
	require.NoError(t, gate("GET", "/endpoints/1"))
}

func TestMetricsProjectionIsInternalOnly(t *testing.T) {
	const path = "/containers/dockerid/json"
	raw := httptest.NewRequest("GET", path+"?metrics=true", nil)
	raw.Header.Set("X-Portainer-Metrics", "true")
	require.Equal(t, "containers.inspect", DockerAccessAction(raw, path))
	internal := WithMetricsInspect(raw)
	require.Equal(t, "metrics.view", DockerAccessAction(internal, path))
	require.Equal(t, "containers.inspect", DockerAccessAction(internal, "/containers/dockerid/top"))
	require.Equal(t, "containers.inspect", DockerAccessAction(raw, path))
}
