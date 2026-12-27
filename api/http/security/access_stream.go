package security

import (
	"context"
	"time"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/pkg/authorization"
)

// WatchStandaloneAccess bounds the lifetime of a long-lived stream. A role
// edit, revoked selection, identity change or lost team membership closes the
// old connection; the caller must obtain a new scoped decision on reconnect.
func WatchStandaloneAccess(ctx context.Context, store dataservices.DataStoreTx, endpoint p.EndpointID, user p.UserID, previous *authorization.StandaloneAccess) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	if store == nil {
		return ctx, cancel
	}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !streamAccessCurrent(store, endpoint, user, previous) {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, cancel
}

func streamAccessCurrent(store dataservices.DataStoreTx, endpoint p.EndpointID, user p.UserID, previous *authorization.StandaloneAccess) bool {
	if previous == nil || previous.Domain == nil {
		// A socket opened before enforcement must also acquire a fresh
		// decision when the environment is migrated.
		d, _, err := authorization.ReadAccessDomain(store, endpoint)
		return err == nil && (d == nil || d.Mode != "enforced")
	}
	if previous.CustomRole == nil {
		return false
	}
	ep, err := store.Endpoint().Endpoint(endpoint)
	if err != nil {
		return false
	}
	if _, err := store.User().Read(user); err != nil {
		return false
	}
	a, err := authorization.StandaloneAccessForUser(store, user, ep)
	return err == nil && a != nil && a.Domain != nil && a.Domain.DaemonID == previous.Domain.DaemonID &&
		a.CustomRole != nil && a.CustomRole.ID == previous.CustomRole.ID && a.CustomRole.Version == previous.CustomRole.Version &&
		a.Decision.SelectedTeamID == previous.Decision.SelectedTeamID
}
