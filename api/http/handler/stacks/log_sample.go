package stacks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

var sampleContainerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

type logSampleRequest struct {
	SourceID, ContainerID, Stream, Parser string
}

type logSampleResponse struct {
	Samples []logexport.Sample
	Skipped int
}

// logSample reads only on explicit request. The client cannot supply a Docker
// path, log options, output destination, or a transform to execute.
// @id LogSample
// @summary Read recent Docker logs for the log mapping editor
// @description Global administrators can preview up to 20 recent events of a verified source without saving or exporting them.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param body body logSampleRequest true "Source, container, stream and input format"
// @success 200 {object} logSampleResponse "Detected fields, newest event first"
// @failure 400 "Invalid sample request"
// @failure 403 "Access denied"
// @failure 409 "Source changed or logs unavailable"
// @router /stacks/log-mappings/sample [post]
func (h *Handler) logSample(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	u, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil || !u.IsAdmin {
		return httperror.Forbidden("Administrator required", nil)
	}
	id, err := strconv.Atoi(r.URL.Query().Get("environmentId"))
	if err != nil || id < 1 {
		return httperror.BadRequest("Invalid environment", nil)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(portainer.EndpointID(id))
	if err != nil || !h.logEnvironmentAvailable(ep) || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Docker access required", nil)
	}
	var req logSampleRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil ||
		!sampleContainerID.MatchString(req.ContainerID) || !slices.Contains([]string{"both", "stdout", "stderr"}, req.Stream) ||
		!slices.Contains([]string{"text", "json", "postgres", "access"}, req.Parser) {
		return httperror.BadRequest("Invalid sample request", nil)
	}
	t := exportTarget{endpoint: ep, rule: logexport.Rule{SourceID: req.SourceID}, replica: logReplica{ID: req.ContainerID}}
	if req.SourceID != "container/"+req.ContainerID {
		var sid portainer.StackID
		if _, err := fmt.Sscanf(req.SourceID, "stack/%d/", &sid); err != nil || sid < 1 {
			return httperror.BadRequest("Invalid source", nil)
		}
		stack, err := h.DataStore.Stack().Read(sid)
		if err != nil || stack.EndpointID != ep.ID || stack.Type != portainer.DockerComposeStack || req.SourceID != fmt.Sprintf("stack/%d/%d", stack.ID, stack.CreationDate) {
			return httperror.Conflict("Stack changed. Refresh the source.", nil)
		}
		t.stack = stack
	}
	timeout := 8 * time.Second
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	if h.DockerClientFactory == nil {
		return httperror.Conflict("Docker unavailable", nil)
	}
	d, err := h.DockerClientFactory.CreateClient(ep, "", &timeout)
	if err != nil {
		return httperror.Conflict("Docker unavailable", nil)
	}
	defer func() { _ = d.Close() }()
	reg, err := h.registration(ep.ID)
	if err != nil {
		return httperror.Conflict("Cannot verify the registered host", nil)
	}
	if reg.HostID != "" {
		host, err := d.Info(ctx)
		if err != nil || host.ID != reg.HostID {
			return httperror.Conflict("Cannot verify the registered host", nil)
		}
	}
	v, err := d.ContainerInspect(ctx, req.ContainerID)
	if err != nil || v.ContainerJSONBase == nil || v.Config == nil {
		return httperror.Conflict("Container unavailable. Refresh the source.", nil)
	}
	t.replica.Name = strings.TrimPrefix(v.Name, "/")
	if t.stack != nil {
		t.replica.Service = v.Config.Labels["com.docker.compose.service"]
	}
	if !t.verify(v) || strings.EqualFold(v.Config.Labels["com.docker.compose.oneoff"], "true") {
		return httperror.Forbidden("Container does not match this export source", nil)
	}
	if v.Config.Tty && req.Stream != "both" {
		return httperror.BadRequest("Select both streams for a TTY container", nil)
	}
	opts := container.LogsOptions{Timestamps: true, Tail: "20", ShowStdout: req.Stream != "stderr", ShowStderr: req.Stream != "stdout"}
	logs, err := d.ContainerLogs(ctx, req.ContainerID, opts)
	if err != nil {
		return httperror.Conflict("Cannot read container logs", nil)
	}
	defer func() { _ = logs.Close() }()
	result, err := readLogSample(logs, v.Config.Tty, t.eventMetadata(v), req.Parser)
	if err != nil {
		return httperror.Conflict("Cannot read this log sample. Use shorter lines or paste an example.", nil)
	}
	return response.JSON(w, result)
}

func readLogSample(rd io.Reader, tty bool, meta logexport.Event, parser string) (logSampleResponse, error) {
	out := logSampleResponse{Samples: []logexport.Sample{}}
	limit := &io.LimitedReader{R: rd, N: 512 << 10}
	err := logexport.ReadLogs(limit, tty, meta, func(event logexport.Event) error {
		if len(out.Samples)+out.Skipped >= 20 {
			return logexport.ErrLimit
		}
		if len(event.Message) > 16<<10 {
			out.Skipped++
			return nil
		}
		sample, err := logexport.SampleEvent(event, parser)
		if errors.Is(err, logexport.ErrFiltered) || errors.Is(err, logexport.ErrMalformed) {
			out.Skipped++
			return nil
		}
		if err != nil {
			return err
		}
		out.Samples = append(out.Samples, sample)
		return nil
	})
	if limit.N == 0 {
		return logSampleResponse{}, logexport.ErrLimit
	}
	slices.Reverse(out.Samples)
	return out, err
}
