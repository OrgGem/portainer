package teammemberships

import (
	"errors"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/pkg/authorization"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
)

var errManaged = errors.New("use Access control to preview changes for assigned teams")

func (h *Handler) writeMembership(operation string, m *p.TeamMembership, previous p.TeamID) *httperror.HandlerError {
	err := h.DataStore.UpdateTx(func(tx dataservices.DataStoreTx) error {
		s, err := authorization.ReadAccessState(tx)
		if err != nil {
			return err
		}
		if authorization.ManagedTeam(s, m.TeamID) || authorization.ManagedTeam(s, previous) {
			return errManaged
		}
		if operation == "create" {
			return tx.TeamMembership().Create(m)
		}
		current, err := tx.TeamMembership().Read(m.ID)
		if err != nil {
			return err
		}
		if current.TeamID != previous {
			return errManaged
		}
		if operation == "delete" {
			return tx.TeamMembership().Delete(m.ID)
		}
		return tx.TeamMembership().Update(m.ID, m)
	})
	if errors.Is(err, errManaged) {
		return httperror.Conflict(errManaged.Error(), err)
	}
	if err != nil {
		return httperror.InternalServerError("Unable to update team membership", err)
	}
	return nil
}
