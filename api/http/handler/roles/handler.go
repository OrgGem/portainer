package roles

import (
	"net/http"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/http/security"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"

	"github.com/gorilla/mux"
)

// Handler is the HTTP handler used to handle role operations.
type Handler struct {
	ReconcileMemberships func(portainer.UserID, ...portainer.TeamID)
	*mux.Router
	DataStore dataservices.DataStore
}

// NewHandler creates a handler to manage role operations.
func NewHandler(bouncer security.BouncerService) *Handler {
	h := &Handler{
		Router: mux.NewRouter(),
	}
	h.Handle("/roles",
		bouncer.AdminAccess(httperror.LoggerHandler(h.roleList))).Methods(http.MethodGet)

	h.Handle("/roles/configuration", bouncer.AdminAccess(httperror.LoggerHandler(h.roleConfiguration))).Methods(http.MethodGet)
	h.Handle("/roles/{id}/policy", bouncer.AdminAccess(httperror.LoggerHandler(h.rolePolicyUpdate))).Methods(http.MethodPut)
	admin := func(method, path string, fn httperror.LoggerHandler) {
		h.Handle("/roles/"+path, bouncer.AdminAccess(fn)).Methods(method)
	}
	admin(http.MethodGet, "assignments", h.assignments)
	admin(http.MethodGet, "history", h.history)
	admin(http.MethodGet, "environments/{id}", h.environment)
	admin(http.MethodPost, "check", h.check)
	admin(http.MethodPost, "preview", h.accessPreview)
	admin(http.MethodPost, "apply", h.accessApply)
	admin(http.MethodPost, "migrations/preview", h.migrationPreview)
	admin(http.MethodPost, "migrations/apply", h.migrationApply)
	admin(http.MethodPost, "migrations/rollback", h.migrationRollback)
	admin(http.MethodPost, "environments/{id}", h.createRole)
	admin(http.MethodPut, "environments/{id}/{roleId}", h.updateRole)
	admin(http.MethodDelete, "environments/{id}/{roleId}", h.deleteRole)
	return h
}

// @id RoleAccessPreview
// @summary Preview a group, role or migration change
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param body body change true "Request"
// @success 200 {object} preview
// @failure 409 "Review the latest revision"
// @router /roles/preview [post]
func (h *Handler) accessPreview(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.change(w, r, false)
}

// @id RoleAccessApply
// @summary Apply a reviewed change atomically
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param body body change true "Request"
// @success 200 {object} preview
// @failure 409 "Review the latest revision"
// @router /roles/apply [post]
func (h *Handler) accessApply(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.change(w, r, true)
}

// @id RoleMigrationPreview
// @summary Compare current access, role assignments and automation
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param body body change true "Request"
// @success 200 {object} preview
// @failure 409 "Review the latest revision"
// @router /roles/migrations/preview [post]
func (h *Handler) migrationPreview(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.change(w, r, false, "compare", "enforce", "rollback")
}

// @id RoleMigrationApply
// @summary Start comparison or enforce a reviewed domain
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param body body change true "Request"
// @success 200 {object} preview
// @failure 409 "Review the latest revision"
// @router /roles/migrations/apply [post]
func (h *Handler) migrationApply(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.change(w, r, true, "compare", "enforce")
}

// @id RoleMigrationRollback
// @summary Return to legacy access if the snapshot is unchanged
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param body body change true "Request"
// @success 200 {object} preview
// @failure 409 "Review the latest revision"
// @router /roles/migrations/rollback [post]
func (h *Handler) migrationRollback(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.change(w, r, true, "rollback")
}

// @id RoleCreateRole
// @summary Create a reviewed environment role
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param body body change true "Request"
// @param id path int true "Environment identifier"
// @success 200 {object} preview
// @failure 409 "Review the latest revision"
// @router /roles/environments/{id} [post]
func (h *Handler) createRole(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.change(w, r, true, "role.create")
}

// @id RoleUpdateRole
// @summary Update a reviewed environment role
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param body body change true "Request"
// @param id path int true "Environment identifier"
// @param roleId path int true "Role identifier"
// @success 200 {object} preview
// @failure 409 "Review the latest revision"
// @router /roles/environments/{id}/{roleId} [put]
func (h *Handler) updateRole(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.change(w, r, true, "role.update")
}

// @id RoleDeleteRole
// @summary Delete a reviewed unassigned environment role
// @description Access is restricted to Portainer administrators.
// @tags roles
// @security ApiKeyAuth
// @security jwt
// @produce json
// @accept json
// @param body body change true "Request"
// @param id path int true "Environment identifier"
// @param roleId path int true "Role identifier"
// @success 200 {object} preview
// @failure 409 "Review the latest revision"
// @router /roles/environments/{id}/{roleId} [delete]
func (h *Handler) deleteRole(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.change(w, r, true, "role.delete")
}
