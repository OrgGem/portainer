package endpoints

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/mux"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/traffic"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/rs/zerolog/log"
)

func (h *Handler) trafficAPI(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	id, err := request.RetrieveNumericRouteVariableValue(r, "id")
	if err != nil {
		return httperror.BadRequest("Invalid environment", err)
	}
	u, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil || !u.IsAdmin {
		return httperror.Forbidden("Administrator required", nil)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(portainer.EndpointID(id))
	if err != nil || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Environment unavailable", err)
	}
	if ep.Type != portainer.AgentOnDockerEnvironment && !(ep.Type == portainer.DockerEnvironment && strings.HasPrefix(ep.URL, "unix://")) {
		return httperror.BadRequest("Select Docker Local or Agent", nil)
	}
	if op := mux.Vars(r)["operationID"]; op != "" {
		status, ok := traffic.Operation(h.DataStore.Connection(), ep.ID, op)
		if !ok {
			return httperror.NotFound("Traffic operation not found", nil)
		}
		return response.JSON(w, map[string]string{"OperationID": op, "Status": status})
	}
	path := mux.Vars(r)["resource"]
	var req traffic.Request
	if r.Method != "GET" {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 262144)).Decode(&req); err != nil {
			return httperror.BadRequest("Invalid traffic request", err)
		}
		switch path {
		case "gateway/actions":
			switch req.Action {
			case "install", "preflight", "stop", "start", "restart", "remove", "repair", "change-images", "reject", "forget":
			default:
				return httperror.BadRequest("Invalid gateway action", nil)
			}
		case "routes":
			req.Action = "draft"
		case "preview", "apply", "rollback":
			req.Action = path
		default:
			return httperror.BadRequest("Invalid traffic operation", nil)
		}
	} else if path == "summary" {
		req.Action = "summary"
		if !traffic.Registered(h.DataStore.Connection(), ep.ID) {
			return response.JSON(w, traffic.Summary{})
		}
	} else if path == "images" {
		req.Action = "images"
	} else {
		req.Action = "status"
	}
	if r.Method != "GET" {
		trace.Enrich(r.Context(), func(e *audit.Event) { e.Action = "haproxy." + req.Action })
	}
	timeout := 120 * time.Second
	ctx := r.Context()
	if r.Method != "GET" {
		ctx = context.WithoutCancel(ctx)
	}

	d, err := h.DockerClientFactory.CreateClient(ep, "", &timeout)
	if err != nil {
		return httperror.Conflict("Docker connection unavailable", err)
	}
	method, actor := r.Method, int(u.UserID)
	execute := func() (traffic.View, error) {
		defer d.Close()
		work, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		v, err := traffic.Execute(work, h.DataStore, ep, d, req, actor)
		if method != "GET" {
			log.Info().Int("environment", id).Int("actor", actor).Str("action", req.Action).Str("operation", v.OperationID).Bool("ok", err == nil).Msg("Traffic management")
		}
		return v, err
	}
	// Interactive clients can wait for verification. Automation can obtain
	// a receipt as soon as the pending revision has been written durably.
	if (path == "apply" || path == "rollback") && r.Header.Get("Prefer") == "respond-async" {
		accepted := make(chan string)
		done := make(chan error, 1)
		req.Accepted = accepted
		// Snapshot before handing work to the goroutine. The HTTP response
		// acknowledges acceptance only; the worker owns the final result.
		entry := trace.Snapshot(ctx)
		go func() {
			v, err := execute()
			if entry.Action != "" && v.OperationID != "" {
				entry.Result = "succeeded"
				if err != nil {
					entry.Result = "failed"
				}
				entry.RunID = v.OperationID
				audit.Record(entry)
			}
			done <- err
		}()
		select {
		case op := <-accepted:
			trace.Enrich(r.Context(), func(e *audit.Event) { e.RunID = op })
			w.Header().Set("Location", "operations/"+op)
			return response.JSONWithStatus(w, map[string]string{"OperationID": op, "Status": "Applying"}, http.StatusAccepted)
		case err := <-done:
			return httperror.Conflict("Traffic change rejected", err)
		}
	}
	v, err := execute()
	if err != nil {
		return httperror.Conflict(err.Error(), nil)
	}
	v.MapHealth()
	if req.Action == "summary" {
		return response.JSON(w, v.Summary())
	}
	return response.JSON(w, v)
}
