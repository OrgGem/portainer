package stacks

import (
	"net/http"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/traffic"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

func (h *Handler) trafficProposals(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	id, err := request.RetrieveNumericRouteVariableValue(r, "id")
	if err != nil {
		return httperror.BadRequest("Invalid stack", nil)
	}
	ctx, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil {
		return httperror.Forbidden("Access denied", nil)
	}
	stack, err := h.DataStore.Stack().Read(portainer.StackID(id))
	if err != nil {
		return httperror.NotFound("Stack unavailable", nil)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(stack.EndpointID)
	if err != nil || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Environment access denied", nil)
	}
	var change *traffic.Suggestion
	if r.Method == "POST" {
		change = &traffic.Suggestion{}
		if decodeControlPayload(w, r, change, 2048) != nil {
			return httperror.BadRequest("Invalid proposal", nil)
		}
	}
	out, err := traffic.Propose(h.DataStore, ep, stack.ID, ctx.UserID, change)
	if err != nil {
		return httperror.Conflict(err.Error(), nil)
	}
	return response.JSON(w, out)
}
