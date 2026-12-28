package useractivity

import (
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/http/security"
	"net/http"
)

type auditStatus struct {
	audit.Status
	Destinations []audit.VectorStatus `json:"destinations"`
}

func (h *Handler) addAudit(b security.BouncerService, a *auditAPI) {
	mount := func(method, path string, fn http.HandlerFunc) {
		handle := b.AdminAccess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if a.journal == nil {
				fail(w, 503, "Audit storage is unavailable")
				return
			}
			fn(w, r)
		}))
		h.Handle("/useractivity/audit/"+path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			handle.ServeHTTP(w, r)
		})).Methods(method)
	}
	mount("GET", "settings", a.getPolicy)
	mount("PUT", "settings", a.savePolicy)
	mount("POST", "retention/preview", a.previewCleanup)
	mount("GET", "status", a.getStatus)
	mount("GET", "events", a.listEvents)
	mount("GET", "events.csv", a.exportEvents)
	mount("GET", "events/{id}", a.readEvent)
	mount("POST", "vector/test", a.testReceiver)
	mount("POST", "vector/replay/preview", a.previewReplay)
	mount("POST", "vector/replay", a.startReplay)
	mount("GET", "jobs/{id}", a.replayStatus)
	mount("POST", "jobs/{id}/cancel", a.cancelReplay)
}

// @summary Read audit settings
// @tags audit
// @security jwt
// @produce json
// @success 200 {object} audit.Settings
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/settings [get]
func (a *auditAPI) getPolicy(w http.ResponseWriter, r *http.Request) {
	a.settings(w, r, "settings")
}

// @summary Update audit settings
// @tags audit
// @security jwt
// @produce json
// @accept json
// @param body body updatePayload true "Audit request"
// @success 200 {object} audit.Settings
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/settings [put]
func (a *auditAPI) savePolicy(w http.ResponseWriter, r *http.Request) {
	a.settings(w, r, "settings")
}

// @summary Preview a retention change
// @tags audit
// @security jwt
// @produce json
// @accept json
// @param body body updatePayload true "Audit request"
// @success 200 {object} audit.Preview
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/retention/preview [post]
func (a *auditAPI) previewCleanup(w http.ResponseWriter, r *http.Request) {
	a.settings(w, r, "retention/preview")
}

// @summary Read audit storage and forwarding health
// @tags audit
// @security jwt
// @produce json
// @success 200 {object} auditStatus
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/status [get]
func (a *auditAPI) getStatus(w http.ResponseWriter, r *http.Request) {
	answer(w, auditStatus{a.journal.Status(), a.forward.Status()})
}

// @summary Query audit events
// @tags audit
// @security jwt
// @produce json
// @param source query string false "Source" Enums(activity,authentication)
// @param from query int false "from"
// @param to query int false "to"
// @param environmentId query int false "environmentId"
// @param stackId query int false "stackId"
// @param actorId query int false "actorId"
// @param q query string false "q"
// @param actor query string false "actor"
// @param actorType query string false "actorType"
// @param containerId query string false "containerId"
// @param category query string false "category"
// @param action query string false "action"
// @param result query string false "result"
// @param correlationId query string false "correlationId"
// @param origin query string false "origin"
// @param method query string false "method"
// @param snapshot query string false "snapshot"
// @param limit query int false "limit"
// @param cursor query string false "cursor"
// @success 200 {object} audit.Page
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/events [get]
func (a *auditAPI) listEvents(w http.ResponseWriter, r *http.Request) {
	a.events(w, r, "events")
}

// @summary Download filtered audit events
// @tags audit
// @security jwt
// @produce text/csv
// @param source query string false "Source" Enums(activity,authentication)
// @param from query int false "from"
// @param to query int false "to"
// @param environmentId query int false "environmentId"
// @param stackId query int false "stackId"
// @param actorId query int false "actorId"
// @param q query string false "q"
// @param actor query string false "actor"
// @param actorType query string false "actorType"
// @param containerId query string false "containerId"
// @param category query string false "category"
// @param action query string false "action"
// @param result query string false "result"
// @param correlationId query string false "correlationId"
// @param origin query string false "origin"
// @param method query string false "method"
// @param snapshot query string false "snapshot"
// @success 200 {string} string
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/events.csv [get]
func (a *auditAPI) exportEvents(w http.ResponseWriter, r *http.Request) {
	a.events(w, r, "events.csv")
}

// @summary Inspect a saved event
// @tags audit
// @security jwt
// @produce json
// @param id path string true "Identifier"
// @param source query string false "Source" Enums(activity,authentication)
// @success 200 {object} audit.Event
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/events/{id} [get]
func (a *auditAPI) readEvent(w http.ResponseWriter, r *http.Request) {
	a.events(w, r, "events/{id}")
}

// @summary Test a trusted Vector receiver
// @tags audit
// @security jwt
// @produce json
// @accept json
// @param body body audit.Destination true "Audit request"
// @success 200 {object} audit.VectorTest
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/vector/test [post]
func (a *auditAPI) testReceiver(w http.ResponseWriter, r *http.Request) {
	a.vector(w, r, "vector/test")
}

// @summary Preview bounded replay
// @tags audit
// @security jwt
// @produce json
// @accept json
// @param body body replayRequest true "Audit request"
// @success 200 {object} audit.Preview
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/vector/replay/preview [post]
func (a *auditAPI) previewReplay(w http.ResponseWriter, r *http.Request) {
	a.vector(w, r, "vector/replay/preview")
}

// @summary Replay retained events
// @tags audit
// @security jwt
// @produce json
// @accept json
// @param body body replayRequest true "Audit request"
// @success 200 {object} audit.ReplayJob
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/vector/replay [post]
func (a *auditAPI) startReplay(w http.ResponseWriter, r *http.Request) {
	a.vector(w, r, "vector/replay")
}

// @summary Read replay status
// @tags audit
// @security jwt
// @produce json
// @param id path string true "Identifier"
// @success 200 {object} audit.ReplayJob
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/jobs/{id} [get]
func (a *auditAPI) replayStatus(w http.ResponseWriter, r *http.Request) {
	a.vector(w, r, "jobs/{id}")
}

// @summary Cancel replay
// @tags audit
// @security jwt
// @produce json
// @param id path string true "Identifier"
// @success 200 {object} object
// @failure 400 "Invalid request"
// @failure 403 "Portainer administrator required"
// @failure 409 "Expired preview or snapshot"
// @failure 429 "Request limit reached"
// @failure 503 "Journal unavailable"
// @router /useractivity/audit/jobs/{id}/cancel [post]
func (a *auditAPI) cancelReplay(w http.ResponseWriter, r *http.Request) {
	a.vector(w, r, "jobs/{id}/cancel")
}
