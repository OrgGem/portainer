package auth

import (
	"testing"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/stretchr/testify/require"
)

func TestSyncReconcilesOnlyCommittedMembershipChanges(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	for _, name := range []string{"managed", "legacy"} {
		require.NoError(t, store.Team().Create(&p.Team{Name: name}))
	}
	s := &p.AccessState{Domains: map[p.EndpointID]*p.AccessDomain{1: {ID: 1, Mode: "comparison", Endpoints: []p.EndpointID{1}, Assignments: map[p.TeamID]int{1: 1}}}}
	require.NoError(t, store.UpdateTx(func(tx dataservices.DataStoreTx) error { return authorization.SaveAccessState(tx, s) }))
	var changed []p.TeamID
	h := &Handler{DataStore: store, ReconcileMemberships: func(user p.UserID, teams ...p.TeamID) {
		require.Equal(t, p.UserID(7), user)
		changed = append(changed, teams...)
	}}
	require.NoError(t, h.syncAccessMemberships(7, "ldap", []p.TeamID{1, 2}))
	require.Equal(t, []p.TeamID{2}, changed, "a managed proposal never provisions access")
	require.NoError(t, h.syncAccessMemberships(7, "ldap", []p.TeamID{1, 2}))
	require.Equal(t, []p.TeamID{2}, changed, "unchanged memberships need no reconciliation")
	require.NoError(t, store.UpdateTx(func(tx dataservices.DataStoreTx) error {
		current, err := authorization.ReadAccessState(tx)
		if err != nil {
			return err
		}
		if err := tx.TeamMembership().Create(&p.TeamMembership{UserID: 7, TeamID: 1, Role: p.TeamMember}); err != nil {
			return err
		}
		current.External, current.Pending = current.Pending, nil
		return authorization.SaveAccessState(tx, current)
	}))
	require.NoError(t, h.syncAccessMemberships(7, "ldap", nil))
	require.Equal(t, []p.TeamID{2, 1}, changed, "external removal reconciles the revoked group")
	members, err := store.TeamMembership().TeamMembershipsByUserID(7)
	require.NoError(t, err)
	require.Equal(t, []p.TeamID{2}, authorization.TeamIDs(members))
}
