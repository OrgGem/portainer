package security

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/system"
	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/stretchr/testify/require"
)

func TestDomainRoutesFailClosed(t *testing.T) {
	role := &p.AccessRole{Enabled: true, Scope: "selected", Permissions: strings.Fields("environment.view containers.view containers.restart volumes.view volumes.browse volumes.mkdir stacks.view stacks.edit config.view config.upload")}
	role.Resources = []p.AccessResource{{Kind: "stack", EndpointID: 2, ID: "4"}}
	access := &authorization.StandaloneAccess{Domain: &p.AccessDomain{Endpoints: []p.EndpointID{2}}, CustomRole: role}
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"GET", "/api/endpoints/2/docker/v1.51/containers/json", true},
		{"POST", "/2/docker/v1.51/containers/x/restart", true},
		{"POST", "/2/docker/v1.51/containers/x/kill", false},
		{"POST", "/2/docker/containers/x/restart?signal=9", false},
		{"POST", "/2/docker/containers/x%2frestart", false},
		{"POST", "/2/docker/build", false},
		{"DELETE", "/2/docker/containers/json", false},
		{"DELETE", "/2/docker/volumes/create", false},
		{"GET", "/2/docker/volumes/create", false},
		{"GET", "/2/docker/events", false},
		{"GET", "/2/docker/containers/x/archive", false},
		{"GET", "/websocket/exec?id=abcd", false},
		{"GET", "/websocket/attach?id=abcd", false},
		{"GET", "/2/docker/v2/browse/ls", false},
		{"POST", "/2/docker/v2/browse/mkdir?volumeID=data", true},
		{"POST", "/2/docker/v2/browse/mkdir?volumeID=data&volumeID=other", false},
		{"GET", "/2/docker/v2/browse/get?volumeID=data", false},
		{"GET", "/stacks/4/controls", true},
		{"GET", "/stacks/5/controls", false},
		{"POST", "/stacks/4/configurations", true},
		{"POST", "/stacks/4/configurations/123/apply", false},
		{"POST", "/stacks/4/configurations/123/rollback", false},
		{"PUT", "/stacks/4", false},
		{"DELETE", "/stacks/4", false},
		{"GET", "/stacks/4/unknown", false},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		require.Equal(t, tc.allowed, allowsDomainRequest(r, access, 2, false), tc.method+" "+tc.path)
	}
}

func TestDomainStreamRevocation(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	ep := &p.Endpoint{ID: 1, Type: p.DockerEnvironment}
	require.NoError(t, store.Endpoint().Create(ep))
	u := &p.User{Username: "viewer", Role: p.StandardUserRole}
	require.NoError(t, store.User().Create(u))
	m := &p.TeamMembership{UserID: u.ID, TeamID: 2, Role: p.TeamMember}
	require.NoError(t, store.TeamMembership().Create(m))
	require.NoError(t, store.Snapshot().Create(&p.Snapshot{EndpointID: ep.ID, Docker: &p.DockerSnapshot{SnapshotRaw: p.DockerSnapshotRaw{Info: system.Info{ID: "host", OSType: "linux"}}}}))
	d := &p.AccessDomain{ID: 1, Endpoints: []p.EndpointID{1}, DaemonID: "host", Mode: "enforced", Roles: []p.AccessRole{{ID: 3, Version: 1, Enabled: true, Scope: "all", Permissions: []string{"environment.view", "containers.view", "containers.logs"}}}, Assignments: map[p.TeamID]int{2: 3}}
	state := &p.AccessState{Revision: 1, Domains: map[p.EndpointID]*p.AccessDomain{1: d}}
	require.NoError(t, authorization.SaveAccessState(store, state))
	previous, err := authorization.StandaloneAccessForUser(store, u.ID, ep)
	require.NoError(t, err)
	require.True(t, streamAccessCurrent(store, 1, u.ID, previous))
	d.Roles[0].Version++
	require.NoError(t, authorization.SaveAccessState(store, state))
	require.False(t, streamAccessCurrent(store, 1, u.ID, previous))
	previous, err = authorization.StandaloneAccessForUser(store, u.ID, ep)
	require.NoError(t, err)
	require.NoError(t, store.TeamMembership().Delete(m.ID))
	require.False(t, streamAccessCurrent(store, 1, u.ID, previous))
}
