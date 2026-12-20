// Package credentials exposes the reusable Git credentials used by GitOps Sources.
package credentials

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gorilla/mux"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	cred "github.com/portainer/portainer/api/gitops/credentials"
	"github.com/portainer/portainer/api/http/security"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

type Handler struct {
	*mux.Router
	db    dataservices.DataStore
	store *cred.Store
	git   portainer.GitService
}

type endpoint func(http.ResponseWriter, *http.Request, source.UserContext, int) *httperror.HandlerError

func NewHandler(db dataservices.DataStore, git portainer.GitService) *Handler {
	h := &Handler{Router: mux.NewRouter(), db: db, store: cred.New(db.Connection()), git: git}
	r := h.PathPrefix("/gitops/credentials").Subrouter()
	r.Handle("", protect(false, h.list)).Methods(http.MethodGet)
	r.Handle("/candidates", protect(true, h.candidates)).Methods(http.MethodGet)
	r.Handle("", protect(true, h.save)).Methods(http.MethodPost)
	r.Handle("/test", protect(true, h.test)).Methods(http.MethodPost)
	r.Handle("/{id}", protect(true, h.save)).Methods(http.MethodPut)
	r.Handle("/{id}", protect(true, h.remove)).Methods(http.MethodDelete)
	r.Handle("/{id}/assign", protect(true, h.assign)).Methods(http.MethodPost)
	return h
}

func protect(adminOnly bool, next endpoint) httperror.LoggerHandler {
	return func(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
		w.Header().Set("Cache-Control", "no-store")
		sc, err := security.RetrieveRestrictedRequestContext(r)
		if err != nil || sc.User == nil {
			return httperror.Forbidden("Authentication required", nil)
		}
		user := source.NewUserContext(sc.User, sc.UserMemberships)
		if adminOnly && !user.IsAdmin() {
			return httperror.Forbidden("Only administrators can manage Git credentials", nil)
		}
		var id int
		if raw, ok := mux.Vars(r)["id"]; ok {
			id, err = strconv.Atoi(raw)
			if err != nil || id <= 0 {
				return httperror.BadRequest("Invalid credential ID", nil)
			}
		}
		return next(w, r, user, id)
	}
}

func decode(w http.ResponseWriter, r *http.Request, body any) *httperror.HandlerError {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	decoder.DisallowUnknownFields()
	// Never echo or log input, including malformed tokens.
	if decoder.Decode(body) != nil || decoder.Decode(new(any)) != io.EOF {
		return httperror.BadRequest("Invalid Git credential request", nil)
	}
	return nil
}

var (
	errInvalidGrant = errors.New("select existing users and teams for credential access")
	errStale        = errors.New("credential or source changed, refresh and try again")
	errInUse        = errors.New("unlink all sources before deleting this credential")
	errDuplicate    = errors.New("a Git credential with this name already exists")
)

func (h *Handler) failure(err error) *httperror.HandlerError {
	switch {
	case errors.Is(err, errInvalidGrant):
		return httperror.BadRequest(err.Error(), nil)
	case errors.Is(err, errStale), errors.Is(err, errInUse), errors.Is(err, errDuplicate), errors.Is(err, source.ErrDuplicateSource):
		return httperror.Conflict(err.Error(), nil)
	case h.db.IsErrObjectNotFound(err):
		return httperror.NotFound("Git credential or source not found", nil)
	default:
		return httperror.InternalServerError("Unable to access Git credentials. Check the data directory and credential key.", nil)
	}
}

func (h *Handler) sources(tx portainer.Transaction) source.ServiceTx {
	return source.NewServiceTx(h.db.Connection(), tx)
}

func (h *Handler) remove(w http.ResponseWriter, _ *http.Request, user source.UserContext, id int) *httperror.HandlerError {
	err := h.db.Connection().UpdateTx(func(tx portainer.Transaction) error {
		if _, err := h.store.Read(tx, id); err != nil {
			return err
		}
		current, err := h.sources(tx).ReadAll(user, linked(id))
		if err != nil {
			return err
		}
		if len(current) > 0 {
			return errInUse
		}
		return h.store.Delete(tx, id)
	})
	if err != nil {
		return h.failure(err)
	}
	return response.Empty(w)
}
