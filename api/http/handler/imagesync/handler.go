// Package imagesync lets administrators copy images between environments.
package imagesync

import (
	"errors"
	"net/http"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/imagesyncjobs"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"

	"github.com/gorilla/mux"
)

// Handler serves the image sync API.
type Handler struct {
	*mux.Router
	bouncer security.BouncerService
	jobs    *imagesyncjobs.Service
}

type payload struct {
	imagesyncjobs.Request
}

func (p *payload) Validate(*http.Request) error { return nil }

// NewHandler returns the handler of /image_sync.
func NewHandler(bouncer security.BouncerService, jobs *imagesyncjobs.Service) *Handler {
	h := &Handler{Router: mux.NewRouter(), bouncer: bouncer, jobs: jobs}
	h.Handle("/image_sync/plan", h.admin(h.plan)).Methods(http.MethodPost)
	h.Handle("/image_sync/jobs", h.admin(h.list)).Methods(http.MethodGet)
	h.Handle("/image_sync/jobs", h.admin(h.create)).Methods(http.MethodPost)
	h.Handle("/image_sync/jobs/{id}/cancel", h.admin(h.cancel)).Methods(http.MethodPost)
	return h
}

func (h *Handler) admin(fn func(http.ResponseWriter, *http.Request, *portainer.User) *httperror.HandlerError) http.Handler {
	return h.bouncer.AdminAccess(httperror.LoggerHandler(func(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
		w.Header().Set("Cache-Control", "no-store")
		ctx, err := security.RetrieveRestrictedRequestContext(r)
		// The token may have been issued before a role change.
		if err != nil || !ctx.IsAdmin || ctx.User == nil || ctx.User.Role != portainer.AdministratorRole {
			return httperror.Forbidden("Administrator required", nil)
		}
		return fn(w, r, ctx.User)
	}))
}

// @id ImageSyncPlan
// @summary Check what an image sync would do
// @description Reports, for each image and destination, whether it would be copied, and changes nothing.
// @description **Access policy**: administrator
// @tags image_sync
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param body body imagesyncjobs.Request true "Source, images and destinations"
// @success 200 {array} imagesyncjobs.Item "Success"
// @failure 400 "Invalid request"
// @failure 403 "Permission denied"
// @router /image_sync/plan [post]
func (h *Handler) plan(w http.ResponseWriter, r *http.Request, _ *portainer.User) *httperror.HandlerError {
	var body payload
	if err := request.DecodeAndValidateJSONPayload(r, &body); err != nil {
		return httperror.BadRequest("Invalid request payload", err)
	}
	items, err := h.jobs.Plan(r.Context(), body.Request)
	if err != nil {
		return httperror.BadRequest(err.Error(), err)
	}
	return response.JSON(w, items)
}

// @id ImageSyncJobList
// @summary List image sync jobs
// @description Returns the queued, running and past jobs with their progress, newest first.
// @description **Access policy**: administrator
// @tags image_sync
// @security ApiKeyAuth
// @security jwt
// @produce json
// @success 200 {array} imagesyncjobs.Job "Success"
// @failure 403 "Permission denied"
// @router /image_sync/jobs [get]
func (h *Handler) list(w http.ResponseWriter, _ *http.Request, _ *portainer.User) *httperror.HandlerError {
	return response.JSON(w, h.jobs.List())
}

// @id ImageSyncJobCreate
// @summary Start an image sync
// @description Queues a job that copies the images. Transfers run one at a time.
// @description **Access policy**: administrator
// @tags image_sync
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param body body imagesyncjobs.Request true "Source, images and destinations"
// @success 200 {object} imagesyncjobs.Job "Success"
// @failure 400 "Invalid request"
// @failure 403 "Permission denied"
// @router /image_sync/jobs [post]
func (h *Handler) create(w http.ResponseWriter, r *http.Request, user *portainer.User) *httperror.HandlerError {
	var body payload
	if err := request.DecodeAndValidateJSONPayload(r, &body); err != nil {
		return httperror.BadRequest("Invalid request payload", err)
	}
	job, err := h.jobs.Submit(r.Context(), body.Request, user.Username)
	if err != nil {
		return httperror.BadRequest(err.Error(), err)
	}
	return response.JSON(w, job)
}

// @id ImageSyncJobCancel
// @summary Cancel an image sync job
// @description **Access policy**: administrator
// @tags image_sync
// @security ApiKeyAuth
// @security jwt
// @param id path string true "Job identifier"
// @success 204 "Success"
// @failure 403 "Permission denied"
// @failure 409 "The job has already finished"
// @router /image_sync/jobs/{id}/cancel [post]
func (h *Handler) cancel(w http.ResponseWriter, r *http.Request, _ *portainer.User) *httperror.HandlerError {
	err := h.jobs.Cancel(mux.Vars(r)["id"])
	if errors.Is(err, imagesyncjobs.ErrNotActive) {
		return httperror.Conflict(err.Error(), err)
	}
	if err != nil {
		return httperror.InternalServerError("Unable to cancel the job", err)
	}
	return response.Empty(w)
}
