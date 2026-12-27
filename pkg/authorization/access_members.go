package authorization

import (
	"fmt"
	"slices"
	"time"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
)

func recordAccessEvent(tx dataservices.DataStoreTx, s *p.AccessState, action, reason string) error {
	s.Revision++
	s.History = append(s.History, p.AccessEvent{At: time.Now().Unix(), Revision: s.Revision, Action: action, Reason: reason})
	if len(s.History) > 500 {
		s.History = s.History[len(s.History)-500:]
	}
	return SaveAccessState(tx, s)
}

// SyncAccessMemberships runs only after a successful identity-provider read.
// Manual memberships never become provider-owned just because names coincide.
func SyncAccessMemberships(tx dataservices.DataStoreTx, user p.UserID, source string, teams []p.TeamID) error {
	s, err := ReadAccessState(tx)
	if err != nil {
		return err
	}
	ms, err := tx.TeamMembership().TeamMembershipsByUserID(user)
	if err != nil {
		return err
	}
	changed := false
	lost := func(m p.AccessMember) bool {
		return m.UserID == user && m.Source == source && !slices.Contains(teams, m.TeamID)
	}
	for _, m := range s.External {
		if !lost(m) {
			continue
		}
		if err := tx.TeamMembership().DeleteTeamMembershipByTeamIDAndUserID(m.TeamID, user); err != nil {
			return err
		}
		for _, d := range s.Domains {
			if d.Assignments[m.TeamID] > 0 {
				sel := d.Selections[user]
				if sel.TeamID == m.TeamID || sel.TeamID == 0 {
					if d.Selections == nil {
						d.Selections = map[p.UserID]p.AccessSelection{}
					}
					d.Selections[user] = p.AccessSelection{TeamID: m.TeamID, RoleID: d.Assignments[m.TeamID], Pending: true}
				}
			}
		}
		changed = true
	}
	s.External = slices.DeleteFunc(s.External, lost)
	n := len(s.Pending)
	s.Pending = slices.DeleteFunc(s.Pending, lost)
	changed = changed || len(s.Pending) != n
	for _, id := range teams {
		if slices.Contains(TeamIDs(ms), id) {
			continue
		}
		if _, err := tx.Team().Read(id); err != nil {
			return err
		}
		m := p.AccessMember{UserID: user, TeamID: id, Source: source}
		if ManagedTeam(s, id) {
			if !slices.Contains(s.Pending, m) {
				s.Pending = append(s.Pending, m)
				changed = true
			}
			continue
		}
		if err := tx.TeamMembership().Create(&p.TeamMembership{UserID: user, TeamID: id, Role: p.TeamMember}); err != nil {
			return err
		}
	}
	if !changed {
		return nil
	}
	return recordAccessEvent(tx, s, "membership.sync", fmt.Sprintf("%s user %d", source, user))
}

// RemoveAccessPrincipal cleans stale selections and provider links on deletion.
// Assigned teams must first be detached with an impact preview.
func RemoveAccessPrincipal(tx dataservices.DataStoreTx, user p.UserID, team p.TeamID) error {
	s, err := ReadAccessState(tx)
	if err != nil {
		return err
	}
	changed := false
	for _, d := range s.Domains {
		for id, sel := range d.Selections {
			if id == user {
				delete(d.Selections, id)
				changed = true
			} else if team > 0 && sel.TeamID == team {
				sel.Pending = true
				d.Selections[id] = sel
				changed = true
			}
		}
	}
	old := len(s.Pending) + len(s.External)
	match := func(m p.AccessMember) bool { return m.TeamID == team || m.UserID == user }
	s.Pending = slices.DeleteFunc(s.Pending, match)
	s.External = slices.DeleteFunc(s.External, match)
	if !changed && len(s.Pending)+len(s.External) == old {
		return nil
	}
	return recordAccessEvent(tx, s, "membership.cleanup", fmt.Sprintf("user %d team %d", user, team))
}
