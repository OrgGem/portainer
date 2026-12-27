package authorization

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	dberrors "github.com/portainer/portainer/api/dataservices/errors"
)

func ReadAccessState(store dataservices.DataStoreTx) (*p.AccessState, error) {
	s := &p.AccessState{Domains: map[p.EndpointID]*p.AccessDomain{}}
	err := store.Role().ReadAccessRecord("state", s)
	if errors.Is(err, dberrors.ErrObjectNotFound) {
		return s, nil
	}
	return s, err
}

type accessIndex struct {
	Revision   int
	ByEndpoint map[p.EndpointID]p.EndpointID
	ByDaemon   map[string]p.EndpointID
}

// SaveAccessState must be called in the same write transaction as membership
// changes. The request path reads only an index and one domain, never history.
func SaveAccessState(tx dataservices.DataStoreTx, s *p.AccessState) error {
	var previous accessIndex
	if err := tx.Role().ReadAccessRecord("index", &previous); err != nil && !errors.Is(err, dberrors.ErrObjectNotFound) {
		return err
	}
	for ep, id := range previous.ByEndpoint {
		if ep == id && s.Domains[id] == nil {
			if err := tx.Role().DeleteAccessRecord(fmt.Sprint("domain-", id)); err != nil {
				return err
			}
		}
	}
	daemons := map[string]bool{}
	idx := accessIndex{s.Revision, map[p.EndpointID]p.EndpointID{}, map[string]p.EndpointID{}}
	for id, d := range s.Domains {
		if d == nil || id <= 0 || id != d.ID || !slices.Contains(d.Endpoints, id) || (d.Mode != "comparison" && d.Mode != "enforced") {
			return errors.New("invalid access domain")
		}
		if d.DaemonID != "" {
			if daemons[d.DaemonID] {
				return errors.New("duplicate daemon binding")
			}
			daemons[d.DaemonID] = true
			if d.Mode == "enforced" {
				idx.ByDaemon[d.DaemonID] = id
			}
		} else if d.Mode == "enforced" {
			return errors.New("missing daemon identity")
		}
		for _, ep := range d.Endpoints {
			if ep <= 0 || idx.ByEndpoint[ep] != 0 {
				return errors.New("duplicate endpoint binding")
			}
			idx.ByEndpoint[ep] = id
		}
		copy := *d
		copy.Snapshot = ""
		if err := tx.Role().WriteAccessRecord(fmt.Sprint("domain-", id), &copy); err != nil {
			return err
		}
	}
	if err := tx.Role().WriteAccessRecord("index", &idx); err != nil {
		return err
	}
	return tx.Role().WriteAccessRecord("state", s)
}

func DomainFor(s *p.AccessState, id p.EndpointID) *p.AccessDomain {
	for _, d := range s.Domains {
		if d.ID == id || slices.Contains(d.Endpoints, id) {
			return d
		}
	}
	return nil
}

func AccessDaemonID(tx dataservices.DataStoreTx, ep p.EndpointID) (string, error) {
	daemon, err := tx.Snapshot().ReadDockerIdentity(ep)
	if errors.Is(err, dberrors.ErrObjectNotFound) {
		return "", nil
	}
	return strings.TrimSpace(daemon), err
}

// Unknown aliases of an enforced daemon are denied until explicitly linked.
// A changed or missing identity never causes a return to legacy authorization.
func ReadAccessDomain(store dataservices.DataStoreTx, ep p.EndpointID) (*p.AccessDomain, int, error) {
	var idx accessIndex
	err := store.Role().ReadAccessRecord("index", &idx)
	if errors.Is(err, dberrors.ErrObjectNotFound) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	id := idx.ByEndpoint[ep]
	var daemon string
	if len(idx.ByDaemon) > 0 {
		daemon, err = AccessDaemonID(store, ep)
		if err != nil {
			return nil, 0, err
		}
		if bound := idx.ByDaemon[daemon]; bound > 0 && id != bound {
			return &p.AccessDomain{ID: bound, Mode: "enforced"}, idx.Revision, nil
		}
	}
	if id == 0 {
		return nil, idx.Revision, nil
	}
	var d p.AccessDomain
	if err := store.Role().ReadAccessRecord(fmt.Sprint("domain-", id), &d); err != nil {
		return nil, 0, err
	}
	if d.ID != id || !slices.Contains(d.Endpoints, ep) {
		return nil, 0, errors.New("invalid access index")
	}
	if d.Mode == "enforced" && (daemon == "" || d.DaemonID != daemon) {
		return &p.AccessDomain{ID: id, Mode: "enforced"}, idx.Revision, nil
	}
	return &d, idx.Revision, nil
}

func ManagedTeam(s *p.AccessState, team p.TeamID) bool {
	for _, d := range s.Domains {
		if d.Assignments[team] != 0 {
			return true
		}
	}
	return false
}

func CheckAccess(s dataservices.DataStoreTx, user p.UserID, ep p.EndpointID, action string, target p.AccessResource) (p.AccessDecision, bool, error) {
	if db, ok := s.(dataservices.DataStore); ok {
		var decision p.AccessDecision
		var enforced bool
		err := db.ViewTx(func(tx dataservices.DataStoreTx) error {
			var err error
			decision, enforced, err = CheckAccess(tx, user, ep, action, target)
			return err
		})
		return decision, enforced, err
	}
	d, rev, err := ReadAccessDomain(s, ep)
	if err != nil || d == nil {
		return p.AccessDecision{}, false, err
	}
	ms, err := s.TeamMembership().TeamMembershipsByUserID(user)
	if err != nil {
		return p.AccessDecision{}, d.Mode == "enforced", err
	}
	decision := DecideAccess(d, user, TeamIDs(ms), action, target)
	decision.Revision = rev
	return decision, d.Mode == "enforced", nil
}
