package stacks

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/rs/zerolog/log"
	"github.com/segmentio/encoding/json"
)

type jobOptions struct {
	Version       int
	ContainerID   string
	From, Until   time.Time
	Header, Array bool
}

// @id LogRuntime
// @summary Read runtime status for an export rule
// @description Global administrator.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param ruleId query string true "Export rule ID"
// @success 200 {object} runtimeStatus "Success"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings/runtime [get]
func (h *Handler) logRuntimeAPI(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	user, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil || !user.IsAdmin {
		return httperror.Forbidden("Administrator required", nil)
	}
	q := r.URL.Query()
	id, err := strconv.Atoi(q.Get("environmentId"))
	if err != nil || id < 1 {
		return httperror.BadRequest("Invalid environment", nil)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(portainer.EndpointID(id))
	if err != nil || !logEnvironmentSupported(ep) || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Docker access required", nil)
	}
	c, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil {
		return httperror.InternalServerError("Cannot read log rules", err)
	}
	ruleID := q.Get("ruleId")
	i := slices.IndexFunc(c.Rules, func(v logexport.Rule) bool { return v.ID == ruleID })
	search := i >= 0 && c.SearchRule(c.Rules[i])
	if i < 0 || search && r.Method != http.MethodGet || !search && !c.HostRule(c.Rules[i]) && !c.ArchiveRule(c.Rules[i]) {
		return httperror.BadRequest("Choose a configured export rule", nil)
	}
	rt := h.exports
	archive := c.ArchiveRule(c.Rules[i])
	var ready bool
	if rt != nil {
		_, ready = c.S3Target(rt.catalog, ep.ID, c.Rules[i].Definition.DestinationID)
	}
	registered, err := logexport.HasCollector(h.DataStore, ep.ID)
	if err != nil {
		return httperror.InternalServerError("Cannot verify collector", err)
	}
	agent := ep.Type == portainer.AgentOnDockerEnvironment
	if agent || registered && r.Method == http.MethodGet {
		if r.Method != http.MethodGet {
			return httperror.BadRequest("Agent exports support continuous mode only", nil)
		}
		st := h.manageCollector(r.Context(), ep, "status", "")
		running := st.Running && !st.Paused && st.Problem == "" && (st.SyncState == "Synced" || !st.HotReload && st.SyncState == "")
		status := runtimeStatus{Request: st.Request, DesiredRevision: st.DesiredRevision, AppliedRevision: st.AppliedRevision, Delivery: "Unknown", Agent: agent, Managed: true, SyncState: st.SyncState, PendingStop: slices.Contains(st.StoppingRules, ruleID), VectorRunning: running, HostReady: running, S3Ready: running && ready, QueueLimit: logexport.ArchiveQueueEvents, Live: exportStats{Problem: st.Problem}}
		if st.Offline {
			status.SyncState = "Offline"
		}
		if st.LocalExportRoot != "" {
			status.HostReady = running && !st.QuotaSuspended && h.localReady(st.collectorRegistration)
			status.S3Ready = false
			if st.Migration == localReview && st.CutoverAt > 0 && st.Applied > 0 {
				status.ReviewFrom = time.Unix(0, st.CutoverAt).Unix() - 5
				if st.ReplayStarted != 0 {
					status.ReviewFrom = time.Unix(0, st.ReplayStarted).Unix() - 5
				}
				status.ReviewUntil = max(st.Applied, time.Unix(0, st.CutoverAt).Unix()) + 1
			}
			if st.QuotaSuspended {
				status.Live.Problem = "Host routes suspended. Check the shared mount, quota and free space"
			}
			if rt != nil {
				rt.mu.Lock()
				status.Job = rt.status[ruleID].Job
				rt.mu.Unlock()
			}
		}
		if running {
			status.Readers = st.Readers[ruleID]
		}
		status.Suspended = c.Rules[i].EnabledBy != 0 && (!running || status.Readers == 0)
		return response.JSON(w, status)
	}
	if r.Method == http.MethodGet {
		var status runtimeStatus
		if rt != nil {
			rt.mu.Lock()
			status = rt.status[ruleID]
			rt.mu.Unlock()
			status.HostReady = rt.host.Available()
			status.VectorRunning = rt.host.Live()
			if archive || search {
				status.S3Ready = ready
				status.QueueLimit = logexport.ArchiveQueueEvents
				rt.archiveMu.Lock()
				worker := rt.archives[ruleID]
				status.VectorRunning = worker.Live()
				if worker.Failed() {
					status.Live.Problem = "Vector reported an S3 delivery error. Check IAM, network and buffer pressure."
				}
				rt.archiveMu.Unlock()
				status.BufferLimit = worker.buffer.Limit
				status.BufferBytes = worker.buffer.Bytes()
				if search && worker.Failed() {
					status.Live.Problem = "Vector reported a Loki error. Check tenant, authentication and connectivity."
				}
				if search && rt.search[ep.ID].Fingerprint() != c.SearchBindings[c.Rules[i].Definition.DestinationID] || archive && !ready {
					status.Suspended = true
				}
			}
		}
		if actor := c.Rules[i].EnabledBy; actor > 0 {
			u, err := h.DataStore.User().Read(actor)
			if err != nil || u == nil || u.Role != portainer.AdministratorRole || rt == nil {
				status.Suspended = true
			}
		}
		return response.JSON(w, status)
	}
	if registered {
		reg, err := h.registration(ep.ID)
		if err != nil || !h.localReady(reg) || archive {
			return httperror.Conflict("Manual export requires a verified Local Host directory", nil)
		}
		room, err := rt.host.CollectorRoom()
		if err != nil || room <= reserveBytes(reg.LocalLimit) {
			return httperror.Conflict("Host quota or free space is insufficient", nil)
		}
	}
	if rt == nil || archive && !ready || !archive && !rt.host.Available() {
		return httperror.Conflict("Storage unavailable or S3 binding has changed", nil)
	}
	var opts jobOptions
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&opts) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) || opts.From.IsZero() || !opts.Until.After(opts.From) || opts.Until.After(time.Now().Add(time.Minute)) || opts.Until.Sub(opts.From) > 24*time.Hour {
		return httperror.BadRequest("Select a valid time range up to 24 hours", nil)
	}
	if opts.Version != c.Version {
		return httperror.Conflict("Settings changed. Reload before exporting", nil)
	}
	targets, err := h.exportTargets(r.Context(), ep, c, ruleID)
	if err != nil {
		return httperror.Conflict("Unable to verify log sources", nil)
	}
	idx := slices.IndexFunc(targets, func(t exportTarget) bool { return t.replica.ID == opts.ContainerID })
	if idx < 0 {
		return httperror.Conflict("Container no longer belongs to this rule", nil)
	}
	target := targets[idx]
	format := target.rule.Definition.Format
	if opts.Header && format.Codec == "JSONL" || opts.Array && format.Codec != "JSONL" {
		return httperror.BadRequest("Invalid format option", nil)
	}
	select {
	case rt.slots <- struct{}{}:
	default:
		return httperror.Conflict("Two exports are already running", nil)
	}
	job := exportJob{ID: uuid.NewString(), State: "Running"}
	busy := false
	rt.update(ruleID, func(s *runtimeStatus) {
		if s.Job.State == "Running" {
			busy = true
			return
		}
		s.Job = job
	})
	if busy {
		<-rt.slots
		return httperror.Conflict("Export already running", nil)
	}
	go h.runExportJob(rt, target, opts, job, user.UserID)
	return response.JSON(w, job)
}

func (h *Handler) runExportJob(rt *logRuntime, target exportTarget, opts jobOptions, job exportJob, actor portainer.UserID) {
	defer func() { <-rt.slots }()
	ctx, cancel := context.WithTimeout(rt.ctx, 2*time.Minute)
	defer cancel()
	def := target.rule.Definition
	ext := strings.ToLower(def.Format.Codec)
	if opts.Array {
		ext = "json"
	}
	path := target.directory() + "/manual/" + job.ID + "." + ext
	produce := func(write func([]byte) error) error {
		engine := logexport.NewFilterEngine(ctx, rt.binary)
		if err := engine.Check(def); err != nil {
			return err
		}
		err := writeExport(def, engine, opts, &job.exportStats, write, func(emit func(logexport.Event) error) error {
			return h.streamLogs(ctx, target, opts.From, opts.Until, emit)
		})
		if err != nil {
			return err
		}
		u, err := h.DataStore.User().Read(actor)
		if err != nil || u == nil || u.Role != portainer.AdministratorRole {
			return errors.New("access revoked")
		}
		c, err := logexport.Read(h.DataStore, target.endpoint.ID)
		if err != nil || !slices.ContainsFunc(c.Rules, func(r logexport.Rule) bool { return r.ID == target.rule.ID && r.Version == target.rule.Version }) {
			return logexport.ErrConflict
		}
		if target.archive != nil && c.S3Bindings[def.DestinationID] != target.archive.Fingerprint() {
			return logexport.ErrConflict
		}
		return nil
	}
	var err error
	if target.archive != nil {
		dest := target.archive
		path = dest.Root(def.DestinationID) + "manual/" + target.relative() + "/" + job.ID + "." + ext + ".gz"
		client, clientErr := dest.Client(ctx)
		if clientErr != nil {
			err = clientErr
		} else {
			err = logexport.PublishS3(ctx, client, *dest, def.DestinationID, path, ext, produce)
		}
	} else {
		err = rt.host.Publish(ctx, path, produce)
	}
	if err == nil {
		job.State = "Completed"
		job.LastPath = path
	} else {
		job.State = "Failed"
		job.Problem = "Check the source, Docker log driver, TTY and storage. No file published."
		if target.archive != nil {
			job.Problem = "S3 export not confirmed. Check the source, IAM role, bucket, network and object key."
		}
		if errors.Is(err, logexport.ErrFilterEngine) || errors.Is(err, logexport.ErrInvalid) {
			job.Problem = "Vector could not evaluate the filter. Check the filter and collector."
		}
		if errors.Is(err, logexport.ErrLimit) {
			job.Problem = "Log or file size limit exceeded. Use a smaller time range."
		}
	}
	log.Info().Int("actor", int(actor)).Int("environment", int(target.endpoint.ID)).Str("rule", target.rule.ID).Str("job", job.ID).Str("state", job.State).Time("from", opts.From).Time("until", opts.Until).Int64("rows", job.Rows).Int64("filtered", job.Filtered).Int64("bytes", job.Bytes).Str("destination", def.DestinationID).Msg("Log export")
	rt.update(target.rule.ID, func(s *runtimeStatus) { s.Job = job })
}

func writeExport(def logexport.Definition, engine *logexport.FilterEngine, opts jobOptions, stats *exportStats, write func([]byte) error, read func(func(logexport.Event) error) error) error {
	send := func(p []byte) error {
		if err := write(p); err != nil {
			return err
		}
		stats.Bytes += int64(len(p))
		return nil
	}
	if opts.Array {
		if err := send([]byte("[")); err != nil {
			return err
		}
	}
	if opts.Header {
		line, err := def.Format.Header()
		if err != nil {
			return err
		}
		if err = send(line); err != nil {
			return err
		}
	}
	err := read(func(e logexport.Event) error {
		data, err := def.EncodeWithFilter(e, engine)
		if errors.Is(err, logexport.ErrFiltered) {
			stats.Filtered++
			return nil
		}
		if errors.Is(err, logexport.ErrMalformed) {
			stats.Dropped++
			return nil
		}
		if err != nil {
			return err
		}
		if opts.Array {
			if stats.Rows > 0 {
				if err := send([]byte(",")); err != nil {
					return err
				}
			}
			data = bytes.TrimSuffix(data, []byte("\n"))
		}
		if err := send(data); err != nil {
			return err
		}
		stats.Rows++
		return nil
	})
	if err != nil {
		return err
	}
	if opts.Array {
		return send([]byte("]\n"))
	}
	return nil
}
