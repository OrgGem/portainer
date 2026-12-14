package stacks

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/rs/zerolog/log"
	"github.com/segmentio/encoding/json"
)

// @id LogCollectorDelivery
// @summary Read current Vector queue metrics and host storage
// @description Global administrator. Counters reset on process restarts.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param containerId query string true "Registered Vector container ID"
// @success 200 {object} logexport.Delivery "Live sample"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Collector changed or unavailable"
// @router /stacks/log-mappings/collector/delivery [get]
func (h *Handler) logCollectorDelivery(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.collectorProbe(w, r, false)
}

// @id LogCollectorRetention
// @summary Preview or confirm a host worker retention policy
// @description Global administrator. Changes retention days for an approved Host destination.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param containerId query string true "Registered Vector container ID"
// @param body body logexport.WorkerChange true "Preview first, then confirm the returned preview ID"
// @success 200 {object} logexport.WorkerResult "Worker confirmation"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Worker unavailable or preview expired"
// @router /stacks/log-mappings/collector/retention [post]
func (h *Handler) logCollectorRetention(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.collectorProbe(w, r, true)
}

func (h *Handler) collectorProbe(w http.ResponseWriter, r *http.Request, edit bool) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	user, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil || !user.IsAdmin {
		return httperror.Forbidden("Administrator required", nil)
	}
	q := r.URL.Query()
	id, err := strconv.Atoi(q.Get("environmentId"))
	if err != nil || id < 1 || q.Get("containerId") == "" {
		return httperror.BadRequest("Select an environment and collector", nil)
	}
	var ep *portainer.Endpoint
	err = h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		var lookup error
		ep, lookup = tx.Endpoint().Endpoint(portainer.EndpointID(id))
		return lookup
	})
	if err != nil || !h.logEnvironmentAvailable(ep) || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Docker Standalone access required", nil)
	}
	var req logexport.WorkerChange
	if edit {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
		if err != nil || json.Unmarshal(raw, &req) != nil || req.EnvironmentID != ep.ID || uuid.Validate(req.DestinationID) != nil ||
			req.Days < 0 || req.Days > 3650 || req.Confirm != (req.PreviewID != "") || req.Confirm && uuid.Validate(req.PreviewID) != nil {
			return httperror.BadRequest("Invalid retention change", nil)
		}
	}
	unavailable := httperror.Conflict("Collector unavailable or changed. Refresh and try again", nil)
	lock := h.collectorLock(ep.ID)
	// Sampling should never delay a stop or an apply. Recheck the
	// registration after sampling to discard results across a reload.
	if edit {
		// A normal reconciliation can overlap a user confirmation. Serialize
		// with the collector and validate the live registration after waiting.
		lock.Lock()
		defer lock.Unlock()
		if r.Context().Err() != nil {
			return unavailable
		}
	} else {
		if !lock.sample.TryLock() {
			return httperror.Conflict("Another sample is in progress. Refresh shortly", nil)
		}
		defer lock.sample.Unlock()
	}
	reg, err := h.registration(ep.ID)
	if err != nil || reg.ContainerID != q.Get("containerId") || reg.Paused || reg.PendingStop || reg.SyncState != "Synced" || h.DockerClientFactory == nil {
		return unavailable
	}
	worker := reg.Storage != nil && reg.Storage.HostWorker
	cfg, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil {
		return unavailable
	}
	var payload []byte
	if edit {
		if !worker || !cfg.HasHost(req.DestinationID) {
			return httperror.BadRequest("Select a registered Host destination", nil)
		}
		payload, err = json.Marshal(req)
		if err != nil {
			return unavailable
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	d, err := h.DockerClientFactory.CreateClient(ep, "", nil)
	if err != nil {
		return unavailable
	}
	defer func() { _ = d.Close() }()
	info, err := d.Info(ctx)
	if err != nil || info.ID == "" || info.ID != reg.HostID || info.OSType != "linux" || info.Swarm.LocalNodeState != "inactive" {
		return unavailable
	}
	valid := func() bool {
		v, err := d.ContainerInspect(ctx, reg.ContainerID)
		return err == nil && ownsCollector(v, reg, ep.ID) && v.State.Running && !v.State.Paused && !v.State.Restarting && v.State.StartedAt == reg.StartedAt
	}
	if !valid() {
		return unavailable
	}
	raw, err := probeLoopback(ctx, d, reg, worker, payload)
	if edit {
		var result logexport.WorkerResult
		ok := err == nil && json.Unmarshal(raw, &result) == nil && result.Applied == req.Confirm && (result.Applied || uuid.Validate(result.PreviewID) == nil) && valid()
		log.Info().Int("actor", int(user.UserID)).Int("environment", id).Str("destination", req.DestinationID).Int("days", req.Days).Bool("confirmed", req.Confirm).Bool("ok", ok).Msg("Collector retention operation")
		if !ok {
			return httperror.Conflict("Worker did not confirm this change. Refresh the policy and preview again", nil)
		}
		return response.JSON(w, result)
	}
	if err != nil || !valid() {
		return unavailable
	}
	current, err := h.registration(ep.ID)
	if err != nil || current.OperationID != reg.OperationID || current.ContainerID != reg.ContainerID || current.Paused || current.PendingStop || current.SyncState != "Synced" {
		return unavailable
	}
	line, metrics, ok := bytes.Cut(raw, []byte("\n"))
	if !ok {
		return unavailable
	}
	sample := logexport.Delivery{CheckedAt: time.Now().Unix(), Destinations: map[string]string{}}
	sample.Rows, sample.MetricsAvailable = logexport.DeliveryRows(metrics, cfg, reg.Readers)
	for i := range sample.Rows {
		sample.Rows[i].JSONFileSegmentBytes = reg.JSONFileSegments[sample.Rows[i].RuleID]
	}
	// Workers from 11H omit Days. Preserve read-only counters during upgrades.
	status := logexport.WorkerStatus{Days: map[string]int{}, Retention: map[string]logexport.RetentionReport{}}
	if worker && json.Unmarshal(line, &status) == nil && status.EnvironmentID == ep.ID && status.LimitBytes > 0 {
		sample.Worker = &status
		for _, dest := range cfg.Destinations {
			if _, ok := status.Days[dest.ID]; ok && dest.Kind == "Host" {
				sample.Destinations[dest.ID] = dest.Name
			}
		}
	}
	return response.JSON(w, sample)
}

// Use the same Docker API path for Local and Agent. The short-lived helper
// has no mounts, no Docker socket and only joins the verified network namespace.
// Pass serialized data as a positional argument, never as shell code.
func probeLoopback(ctx context.Context, d *client.Client, reg collectorRegistration, worker bool, payload []byte) ([]byte, error) {
	const metrics = "http://" + logexport.MetricsAddress + "/metrics"
	const base = "http://" + logexport.WorkerAddress
	script := "printf '\\n'; wget -Y off -T 4 -qO- " + metrics + " || true"
	if worker {
		script = "wget -Y off -T 4 -qO- " + base + "/status || true; " + script
	}
	if len(payload) > 0 {
		script = `exec wget -Y off -T 10 -qO- --post-data="$1" ` + base + "/retention"
	}
	id, image := reg.ContainerID, reg.InstalledImage
	if imageVersion(image) == "" {
		return nil, logexport.ErrInvalid
	}
	if image == "" {
		image = collectorImage
	}
	conf := &container.Config{Image: image, User: "65532:65532", Entrypoint: []string{"/bin/sh", "-ec"}, Cmd: []string{script, "sh", string(payload)}, Labels: map[string]string{"io.portainer.log-export.exclude": "true", "io.portainer.log-export.helper": "true"}}
	host := &container.HostConfig{NetworkMode: container.NetworkMode("container:" + id), ReadonlyRootfs: true, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"}, LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "2m", "max-file": "1"}}}
	helper, err := d.ContainerCreate(ctx, conf, host, nil, nil, "")
	if err != nil {
		return nil, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := d.ContainerRemove(cleanup, helper.ID, container.RemoveOptions{Force: true}); err != nil {
			log.Warn().Str("helper", helper.ID).Msg("Cannot remove collector probe")
		}
	}()
	if err := runCollectorHelper(ctx, d, helper.ID, nil); err != nil {
		return nil, err
	}
	stream, err := d.ContainerLogs(ctx, helper.ID, container.LogsOptions{ShowStdout: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var output bytes.Buffer
	if _, err := stdcopy.StdCopy(&output, io.Discard, io.LimitReader(stream, 2<<20)); err != nil || output.Len() > 1<<20 {
		return nil, logexport.ErrStorage
	}
	return output.Bytes(), nil
}
