package stacks

import (
	"context"
	"errors"
	"io"
	"io/fs"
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
)

type archiveVersion struct {
	Version        int
	Codec, Service string
	Fields         logexport.ArchiveFields
}

// The previous definition is retained by the mapping editor. Never interpret
// earlier partitions using a newer schema, especially positional CSV columns.
func archiveRule(c logexport.Config, r logexport.Rule, version int) (logexport.Rule, bool) {
	if version < 1 {
		return logexport.Rule{}, false
	}
	if r.Version != version {
		if r.Previous == nil || version != r.Version-1 {
			return logexport.Rule{}, false
		}
		r.Definition = *r.Previous
		r.Version = version
	}
	return r, c.HostRule(r)
}

func archiveVersions(c logexport.Config, r logexport.Rule) []archiveVersion {
	var out []archiveVersion
	for _, v := range []int{r.Version, r.Version - 1} {
		if rule, ok := archiveRule(c, r, v); ok {
			out = append(out, archiveVersion{Version: v, Codec: rule.Definition.Format.Codec, Service: rule.Definition.Service, Fields: logexport.SearchableFields(rule)})
		}
	}
	return out
}

type archiveRequest struct {
	RuleID, Service string
	RuleVersion     int
	logexport.ArchiveFilter
}

type archiveResponse struct {
	logexport.ArchivePage
	Files   int
	Partial bool
	Fields  logexport.ArchiveFields
}

func (q archiveRequest) validate() bool {
	return uuid.Validate(q.RuleID) == nil && q.RuleVersion > 0 && !q.From.IsZero() && q.From.Year() >= 1970 &&
		q.Until.After(q.From) && q.Until.Sub(q.From) <= 7*24*time.Hour &&
		q.Limit >= 1 && q.Limit <= 1000 && len(q.Search) <= 256 && len(q.ContainerName) <= 255 &&
		!(q.ContainerID != "" && q.ContainerName != "") && !strings.ContainsAny(q.Search+q.ContainerName, "\r\n\x00")
}

// @id LogArchive
// @summary Search retained Host log files for one saved mapping version
// @description Requires administrator or scoped archive search rights. From is inclusive and Until is exclusive. For mappings without a saved timestamp, results cover the intersecting UTC hour partitions.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param body body archiveRequest true "Host rule, saved version, service, interval and filters"
// @success 200 {object} archiveResponse
// @failure 400 "Invalid search"
// @failure 403 "Access denied"
// @failure 409 "Archive unavailable"
// @failure 429 "Too many searches"
// @router /stacks/log-mappings/archive [post]
func (h *Handler) logArchive(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	actor, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil {
		return httperror.Forbidden("Authentication required", nil)
	}
	env, err := strconv.Atoi(r.URL.Query().Get("environmentId"))
	var q archiveRequest
	if err != nil || env < 1 || decodeControlPayload(w, r, &q, 8192) != nil || !q.validate() {
		return httperror.BadRequest("Select a mapping, a time range up to 7 days and a limit of 1–1000 lines", nil)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(portainer.EndpointID(env))
	if err != nil || !logEnvironmentSupported(ep) || ep.Type == portainer.EdgeAgentOnDockerEnvironment || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Local or Agent Docker access required", nil)
	}
	if !actor.IsAdmin && (actor.Access == nil || actor.RoleEndpointID != ep.ID || !actor.Access.AllowsFeature("archive.search")) {
		return httperror.Forbidden("Archive search permission required", nil)
	}
	cfg, err := logexport.Read(h.DataStore, ep.ID)
	i := slices.IndexFunc(cfg.Rules, func(rule logexport.Rule) bool { return rule.ID == q.RuleID })
	if err != nil || i < 0 {
		return httperror.Conflict("Mapping unavailable. Refresh Log mappings.", nil)
	}
	rule, ok := archiveRule(cfg, cfg.Rules[i], q.RuleVersion)
	if !ok {
		return httperror.Conflict("This Host archive version is no longer available. Refresh Log mappings.", nil)
	}
	if !actor.IsAdmin {
		stacks, err := h.DataStore.Stack().ReadAll()
		if err != nil || !allowsLogSource(actor.Access, logSourceTarget(ep.ID, stacks, rule.SourceID, q.Service), "archive.search") {
			return httperror.Forbidden("Archive source access denied", nil)
		}
	}
	// Authorization follows the retained rule in this environment. A container
	// may already have been removed or replaced by a same-name replica.
	dir, err := dailyDirectory(ep, rule, q.Service)
	if err != nil || !fs.ValidPath(dir) || strings.Contains(dir, "\\") || uuid.Validate(rule.Definition.DestinationID) != nil {
		return httperror.BadRequest("Choose a matching Compose service or a standalone rule", nil)
	}
	search, err := logexport.NewArchiveSearch(rule, q.ArchiveFilter)
	if err != nil {
		return httperror.BadRequest("Choose filters supported by the saved output fields", nil)
	}
	select {
	case h.archiveReads <- struct{}{}:
		defer func() { <-h.archiveReads }()
	default:
		return httperror.NewError(http.StatusTooManyRequests, "Other archive searches are running. Try again shortly.", nil)
	}
	reg, err := h.registration(ep.ID)
	if err != nil || reg.ImageChange != nil {
		return httperror.Conflict("Cannot verify the archive. Check the collector.", nil)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	result := archiveResponse{Fields: logexport.SearchableFields(rule)}
	remaining := int64(128 << 20)
	codec := strings.ToLower(rule.Definition.Format.Codec)
	visit := func(day time.Time, name string, size int64, src io.Reader) error {
		hour, ext, ok := logexport.ArchivePartition(name)
		if !ok || ext != codec {
			return nil
		}
		at := day.Add(time.Duration(hour) * time.Hour)
		if !at.Before(q.Until) || !q.From.Before(at.Add(time.Hour)) {
			return nil
		}
		if size < 0 || remaining <= 0 {
			return errArchiveLimit
		}
		result.Files++
		if err := search.Scan(ctx, at, io.LimitReader(src, min(remaining, size))); err != nil {
			return err
		}
		remaining -= size
		if remaining < 0 {
			return errArchiveLimit
		}
		return nil
	}
	switch {
	case reg.HostID != "" && reg.ContainerID != "":
		err = h.readManagedArchive(ctx, ep, reg, dir, rule.Definition.Format.Codec, q.From, q.Until, visit)
	case ep.Type == portainer.DockerEnvironment && reg.HostID == "" && reg.ContainerID == "" && h.exports != nil && h.exports.host != nil:
		err = h.exports.host.VisitArchiveCodec(ctx, dir, rule.Definition.Format.Codec, q.From, q.Until, visit)
	default:
		return httperror.Conflict("No readable Host archive is configured for this environment.", nil)
	}
	switch {
	case errors.Is(err, errArchiveLimit), errors.Is(err, logexport.ErrLimit), errors.Is(err, context.DeadlineExceeded), ctx.Err() != nil:
		result.Partial = true
	case err != nil:
		return httperror.Conflict("Cannot read this archive. Check the registered host, collector and volume.", nil)
	}
	// A rule edit/removal or collector replacement during a long scan must not
	// attach old records to a different mapping.
	current, err := logexport.Read(h.DataStore, ep.ID)
	latest, regErr := h.registration(ep.ID)
	if err != nil || current.Version != cfg.Version || regErr != nil || latest.ContainerID != reg.ContainerID || latest.HostID != reg.HostID || latest.Volume != reg.Volume || latest.LocalExportRoot != reg.LocalExportRoot {
		return httperror.Conflict("Mapping or collector changed. Refresh Log mappings.", nil)
	}
	result.ArchivePage = search.Page()
	return response.JSON(w, result)
}
