package stacks

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/rs/zerolog/log"
	"github.com/segmentio/encoding/json"
)

const retentionInterval = 15 * time.Minute

type retentionManager struct {
	// A successful disable must never be followed by removal under a stale policy.
	mu   sync.Mutex
	last map[portainer.EndpointID]map[string]logexport.RetentionReport
}

type retentionRequest struct {
	Version                    int
	DestinationID              string
	ContinuousDays, ManualDays int
	Action                     string
	ConfirmDelete              bool
}
type retentionResponse struct {
	Version                    int
	Destinations               []logexport.Destination
	Policies                   map[string]logexport.RetentionPolicy `extensions:"x-nullable"`
	Last                       map[string]logexport.RetentionReport `extensions:"x-nullable"`
	LimitBytes, RemainingBytes int64
}

// @id LogRetention
// @summary Read Local Host retention policies
// @description Global administrator.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId query int true "Docker environment ID"
// @success 200 {object} retentionResponse "Success"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings/retention [get]
func (h *Handler) logRetentionAPI(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	user, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil || !user.IsAdmin {
		return httperror.Forbidden("Administrator required", nil)
	}
	id, err := strconv.Atoi(r.URL.Query().Get("environmentId"))
	if err != nil || id < 1 {
		return httperror.BadRequest("Invalid environment", nil)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(portainer.EndpointID(id))
	if err != nil || ep.Type != portainer.DockerEnvironment || !strings.HasPrefix(ep.URL, "unix://") || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Local Docker access required", nil)
	}
	if reg, err := h.registration(ep.ID); err != nil || reg.ContainerID != "" && !h.localReady(reg) {
		return httperror.Conflict("Manage retention on the Docker collector host", nil)
	}
	var payload retentionRequest
	if r.Method != http.MethodGet {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&payload) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
			return httperror.BadRequest("Invalid retention settings", nil)
		}
	}
	h.retention.mu.Lock()
	defer h.retention.mu.Unlock()
	c, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil {
		return httperror.InternalServerError("Cannot read retention policies", err)
	}
	if r.Method == http.MethodGet {
		state := retentionResponse{Version: c.Version, Destinations: []logexport.Destination{}, Policies: c.Retention, Last: h.retention.last[ep.ID]}
		for _, d := range c.Destinations {
			if d.Kind == "Host" {
				state.Destinations = append(state.Destinations, d)
			}
		}
		if h.exports != nil && h.exports.host != nil {
			state.LimitBytes = h.exports.host.LimitBytes()
			state.RemainingBytes = h.exports.host.RemainingBytes()
		}
		return response.JSON(w, state)
	}
	dest := payload.DestinationID
	if !c.HasHost(dest) {
		return httperror.BadRequest("Select an existing Host destination", nil)
	}
	if payload.Version != c.Version {
		return httperror.Conflict("Settings changed. Reload before continuing", nil)
	}
	var policy *logexport.RetentionPolicy
	switch payload.Action {
	case "disable":
		if r.Method != http.MethodPut {
			return httperror.BadRequest("Invalid action", nil)
		}
	case "preview", "enable":
		if h.exports == nil || h.exports.host == nil {
			return httperror.Conflict("Host storage is not configured", nil)
		}
		policy = &logexport.RetentionPolicy{ContinuousDays: payload.ContinuousDays, ManualDays: payload.ManualDays, UpdatedBy: user.UserID, UpdatedAt: time.Now().Unix()}
		if !policy.Valid() {
			return httperror.BadRequest("Choose 1 to 3650 days for at least one export type, or 0 to keep a type indefinitely", nil)
		}
		if payload.Action == "preview" && r.Method == http.MethodPost {
			report, err := h.exports.host.Retain(r.Context(), ep.ID, dest, *policy, time.Now(), false)
			if err != nil {
				return httperror.Conflict("Cannot safely inspect this destination", nil)
			}
			return response.JSON(w, report)
		}
		if r.Method != http.MethodPut || payload.Action != "enable" || !payload.ConfirmDelete {
			return httperror.BadRequest("Confirm automatic file deletion before enabling", nil)
		}
	default:
		return httperror.BadRequest("Unknown retention action", nil)
	}
	if err := logexport.SaveRetention(h.DataStore, ep.ID, payload.Version, dest, policy); err != nil {
		if errors.Is(err, logexport.ErrConflict) {
			return httperror.Conflict("Settings changed. Reload before continuing", nil)
		}
		return httperror.InternalServerError("Cannot save retention policy", err)
	}
	delete(h.retention.last[ep.ID], dest)
	log.Info().Int("actor", int(user.UserID)).Int("environment", id).Str("destination", dest).Str("action", payload.Action).Int("continuousDays", payload.ContinuousDays).Int("manualDays", payload.ManualDays).Msg("Host log retention policy changed")
	return response.Empty(w)
}

func (h *Handler) runRetention(ctx context.Context) {
	timer := time.NewTicker(retentionInterval)
	defer timer.Stop()
	for {
		h.sweepRetention(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}
func (h *Handler) sweepRetention(ctx context.Context, now time.Time) {
	endpoints, err := h.DataStore.Endpoint().Endpoints()
	if err != nil {
		log.Warn().Msg("Cannot load environments for log retention")
		return
	}
	for _, ep := range endpoints {
		if ctx.Err() != nil {
			return
		}
		if ep.Type != portainer.DockerEnvironment || !strings.HasPrefix(ep.URL, "unix://") {
			continue
		}
		if reg, err := h.registration(ep.ID); err == nil && (reg.ContainerID == "" || h.localReady(reg)) {
			h.cleanEnvironment(ctx, ep.ID, now)
		}
	}
}

func (h *Handler) cleanEnvironment(ctx context.Context, id portainer.EndpointID, now time.Time) {
	m := &h.retention
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := logexport.Read(h.DataStore, id)
	if err != nil {
		log.Warn().Int("environment", int(id)).Msg("Cannot load log retention policies")
		return
	}
	if len(c.Retention) == 0 {
		return
	}
	if m.last == nil {
		m.last = make(map[portainer.EndpointID]map[string]logexport.RetentionReport)
	}
	if m.last[id] == nil {
		m.last[id] = make(map[string]logexport.RetentionReport)
	}
	for dest, p := range c.Retention {
		if ctx.Err() != nil {
			return
		}
		if !p.Valid() || !c.HasHost(dest) {
			continue
		}
		report := logexport.RetentionReport{CheckedAt: now.Unix()}
		actor, err := h.DataStore.User().Read(p.UpdatedBy)
		if err != nil || actor == nil || actor.Role != portainer.AdministratorRole {
			report.Problem = "Cleanup suspended. A global administrator must reapprove this policy."
		} else {
			report, err = h.exports.host.Retain(ctx, id, dest, p, now, true)
			if err != nil || report.Failed > 0 {
				report.Problem = "Incomplete cleanup. Check storage access."
			}
		}
		m.last[id][dest] = report
		if report.Removed.Files > 0 || report.Problem != "" {
			log.Info().Int("environment", int(id)).Str("destination", dest).Int("actor", int(p.UpdatedBy)).Int("removed", report.Removed.Files).Int64("bytes", report.Removed.Bytes).Int("failed", report.Failed).Str("problem", report.Problem).Msg("Host log retention sweep")
		}
		if report.Removed.Files > 0 {
			h.exports.refresh()
		}
	}
}
