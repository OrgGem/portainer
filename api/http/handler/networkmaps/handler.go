// Package networkmaps manages the documented layer of Network Map. No engine
// clients are involved, including when a referenced environment is offline.
package networkmaps

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/endpoint"
	"github.com/portainer/portainer/api/http/security"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

type Handler struct {
	*mux.Router
	bouncer security.BouncerService
	db      portainer.Connection
}

type Metadata struct {
	ID        string           `json:"id"`
	OwnerID   portainer.UserID `json:"ownerId"`
	Revision  int              `json:"revision"`
	Access    string           `json:"access"`
	UpdatedAt int64            `json:"updatedAt"`
}

type Diagram struct {
	Metadata
	Body Body `json:"body"`
}

// Decode only the fields needed for the picker when listing diagrams.
type Summary struct {
	Metadata
	Body struct {
		Name           string                 `json:"name"`
		EnvironmentIDs []portainer.EndpointID `json:"environmentIds"`
	} `json:"body"`
}

type payload struct {
	Revision int    `json:"revision"`
	Access   string `json:"access"`
	Body     Body   `json:"body"`
}

func NewHandler(bouncer security.BouncerService, db portainer.Connection) *Handler {
	h := &Handler{Router: mux.NewRouter(), bouncer: bouncer, db: db}
	h.Handle("/network-maps", h.admin(h.list)).Methods(http.MethodGet)
	h.Handle("/network-maps", h.admin(h.create)).Methods(http.MethodPost)
	h.Handle("/network-maps/{id}", h.admin(h.read)).Methods(http.MethodGet)
	h.Handle("/network-maps/{id}", h.admin(h.update)).Methods(http.MethodPut)
	h.Handle("/network-maps/{id}", h.admin(h.remove)).Methods(http.MethodDelete)
	return h
}

type endpointAccess uint8

const (
	endpointUnknown endpointAccess = iota
	endpointAllowed
	endpointDeleted
	endpointDenied
)

// Each request gets a fresh authorization cache for its single DB transaction.
type viewer struct {
	id       portainer.UserID
	unscoped bool
	allowed  map[portainer.EndpointID]endpointAccess
}

func (h *Handler) admin(fn func(http.ResponseWriter, *http.Request, viewer) *httperror.HandlerError) http.Handler {
	return h.bouncer.AdminAccess(httperror.LoggerHandler(func(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
		w.Header().Set("Cache-Control", "no-store")
		ctx, err := security.RetrieveRestrictedRequestContext(r)
		// The token may have been issued before a role change.
		if err != nil || !ctx.IsAdmin || ctx.User == nil || ctx.User.Role != portainer.AdministratorRole {
			return httperror.Forbidden("Administrator required", nil)
		}
		scoped, _ := security.RetrieveScopedTokenData(r)
		unscoped := scoped == nil || scoped.EndpointID == portainer.UnscopedToken
		return fn(w, r, viewer{
			id:       ctx.UserID,
			unscoped: unscoped,
			allowed:  make(map[portainer.EndpointID]endpointAccess),
		})
	}))
}

func (h *Handler) endpointState(tx portainer.ReadTransaction, r *http.Request, v viewer, id portainer.EndpointID) endpointAccess {
	if state, cached := v.allowed[id]; cached {
		return state
	}
	var ep portainer.Endpoint
	err := tx.GetObject(endpoint.BucketName, h.db.ConvertToKey(int(id)), &ep)
	var state endpointAccess
	switch {
	case dataservices.IsErrObjectNotFound(err):
		state = endpointDeleted
	case err != nil:
		state = endpointDenied
	case (ep.Type == portainer.DockerEnvironment || ep.Type == portainer.AgentOnDockerEnvironment) &&
		ep.ContainerEngine != portainer.ContainerEnginePodman &&
		h.bouncer.AuthorizedEndpointOperation(r, &ep) == nil:
		state = endpointAllowed
	default:
		state = endpointDenied
	}
	v.allowed[id] = state
	return state
}

func (h *Handler) accessible(tx portainer.ReadTransaction, r *http.Request, v viewer, ids []portainer.EndpointID, allowDeleted bool) bool {
	for _, id := range ids {
		switch h.endpointState(tx, r, v, id) {
		case endpointAllowed:
		case endpointDeleted:
			if !allowDeleted {
				return false
			}
		default:
			return false
		}
	}
	return len(ids) > 0
}

func (m Metadata) visibleTo(v viewer) bool {
	return m.OwnerID == v.id || m.Access == "view" || m.Access == "edit"
}

// @id NetworkMapList
// @summary List visible infrastructure diagrams
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @produce json
// @success 200 {array} Summary
// @router /network-maps [get]
func (h *Handler) list(w http.ResponseWriter, r *http.Request, v viewer) *httperror.HandlerError {
	rows := []Summary{}
	err := h.db.ViewTx(func(tx portainer.Transaction) error {
		return tx.GetAll(endpoint.NetworkMapsBucket, &Summary{}, func(obj any) (any, error) {
			row := obj.(*Summary)
			allowDeleted := row.OwnerID == v.id && v.unscoped
			if row.visibleTo(v) && h.accessible(tx, r, v, row.Body.EnvironmentIDs, allowDeleted) {
				rows = append(rows, *row)
			}
			return &Summary{}, nil
		})
	})
	return response.TxResponse(w, rows, err)
}

func (h *Handler) load(tx portainer.ReadTransaction, r *http.Request, v viewer, d *Diagram) error {
	err := tx.GetObject(endpoint.NetworkMapsBucket, []byte(mux.Vars(r)["id"]), d)
	if err != nil && !dataservices.IsErrObjectNotFound(err) {
		return err
	}
	// Do not reveal whether a private diagram exists. An unscoped owner may
	// still inspect, repair, or delete their own diagram after a referenced
	// environment is deleted from Portainer.
	allowDeleted := d.OwnerID == v.id && v.unscoped
	if err != nil || !d.visibleTo(v) || !h.accessible(tx, r, v, d.Body.EnvironmentIDs, allowDeleted) {
		return httperror.NotFound("Diagram unavailable", nil)
	}
	return nil
}

// @id NetworkMapInspect
// @summary Read a saved infrastructure diagram
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param id path string true "Diagram ID"
// @success 200 {object} Diagram
// @failure 404 "Diagram unavailable"
// @router /network-maps/{id} [get]
func (h *Handler) read(w http.ResponseWriter, r *http.Request, v viewer) *httperror.HandlerError {
	var d Diagram
	err := h.db.ViewTx(func(tx portainer.Transaction) error { return h.load(tx, r, v, &d) })
	return response.TxResponse(w, d, err)
}

// @id NetworkMapCreate
// @summary Save a new infrastructure diagram
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param body body payload true "Diagram with revision 0"
// @success 200 {object} Diagram
// @failure 400 "Invalid diagram"
// @failure 403 "Access denied"
// @router /network-maps [post]
func (h *Handler) create(w http.ResponseWriter, r *http.Request, v viewer) *httperror.HandlerError {
	return h.save(w, r, v, true)
}

// @id NetworkMapUpdate
// @summary Save a revision of an infrastructure diagram
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param id path string true "Diagram ID"
// @param body body payload true "Diagram with current revision"
// @success 200 {object} Diagram
// @failure 400 "Invalid diagram"
// @failure 403 "Access denied"
// @failure 404 "Diagram unavailable"
// @failure 409 "Revision conflict"
// @router /network-maps/{id} [put]
func (h *Handler) update(w http.ResponseWriter, r *http.Request, v viewer) *httperror.HandlerError {
	return h.save(w, r, v, false)
}

func (h *Handler) save(w http.ResponseWriter, r *http.Request, v viewer, create bool) *httperror.HandlerError {
	var p payload
	if err := decodePayload(http.MaxBytesReader(w, r.Body, 512<<10), &p); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return httperror.NewError(http.StatusRequestEntityTooLarge, "Diagram exceeds 512 KiB", nil)
		}
		return httperror.BadRequest("Invalid diagram JSON", nil)
	}
	if p.Access != "private" && p.Access != "view" && p.Access != "edit" {
		return httperror.BadRequest("Invalid diagram access", nil)
	}
	if (create && p.Revision != 0) || (!create && p.Revision <= 0) {
		return httperror.BadRequest("Invalid diagram revision", nil)
	}
	if err := p.Body.Validate(); err != nil {
		return httperror.BadRequest("Invalid diagram", err)
	}
	var d Diagram
	err := h.db.UpdateTx(func(tx portainer.Transaction) error {
		if create {
			d.ID = uuid.NewString()
			d.OwnerID = v.id
		} else {
			if err := h.load(tx, r, v, &d); err != nil {
				return err
			}
			if d.OwnerID != v.id && (d.Access != "edit" || p.Access != d.Access || !slices.Equal(p.Body.EnvironmentIDs, d.Body.EnvironmentIDs)) {
				return httperror.Forbidden("Only the owner may change sharing or environments", nil)
			}
			if d.Revision != p.Revision {
				return httperror.Conflict("Diagram has changed. Reload before saving.", nil)
			}
		}
		if !h.accessible(tx, r, v, p.Body.EnvironmentIDs, false) {
			return httperror.Forbidden("Environment unavailable", nil)
		}
		d.Body = p.Body
		d.Access = p.Access
		d.Revision++
		d.UpdatedAt = time.Now().Unix()
		return tx.UpdateObject(endpoint.NetworkMapsBucket, []byte(d.ID), &d)
	})
	return response.TxResponse(w, d, err)
}

// @id NetworkMapDelete
// @summary Delete your own infrastructure diagram
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @param id path string true "Diagram ID"
// @param revision query int true "Current revision"
// @success 204 "Deleted"
// @failure 403 "Access denied"
// @failure 404 "Diagram unavailable"
// @failure 409 "Revision conflict"
// @router /network-maps/{id} [delete]
func (h *Handler) remove(w http.ResponseWriter, r *http.Request, v viewer) *httperror.HandlerError {
	q := r.URL.Query()
	rev, err := strconv.Atoi(q.Get("revision"))
	if err != nil || rev <= 0 || len(q["revision"]) != 1 {
		return httperror.BadRequest("Invalid diagram revision", nil)
	}
	err = h.db.UpdateTx(func(tx portainer.Transaction) error {
		var d Diagram
		if err := h.load(tx, r, v, &d); err != nil {
			return err
		}
		if d.OwnerID != v.id {
			return httperror.Forbidden("Only the owner may delete this diagram", nil)
		}
		if rev != d.Revision {
			return httperror.Conflict("Diagram has changed. Reload before deleting.", nil)
		}
		return tx.DeleteObject(endpoint.NetworkMapsBucket, []byte(d.ID))
	})
	return response.TxEmptyResponse(w, err)
}
