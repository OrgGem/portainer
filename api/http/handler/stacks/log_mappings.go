package stacks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/portainer/portainer/api/stacks/stackconfig"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/rs/zerolog/log"
	"github.com/segmentio/encoding/json"
)

type logReplica struct{ ID, Name, Service string }
type logSource struct {
	GrafanaURL string `json:",omitempty"`
	ID, Name   string
	StackID    portainer.StackID
	Services   []string
	Containers []logReplica
}
type logEnvironment struct {
	Agent bool `json:",omitempty"`
	ID    portainer.EndpointID
	Name  string
}
type logSearchSettings struct{ Name, Binding string }
type logDetails struct {
	Search  *logSearchSettings `json:",omitempty"`
	catalog []logexport.S3Target
	logEnvironment
	Global, Offline bool
	Sources         []logSource
	Config          logexport.Config
}
type logRow struct {
	FilterMode                                                                      string `json:",omitempty"`
	ConditionCount                                                                  int    `json:",omitempty"`
	Environment                                                                     logEnvironment
	ID, SourceID, Name, Service, Path, Destination, Kind, Codec, TemplateID, Status string
	Version                                                                         int
	StackID                                                                         portainer.StackID
	Containers                                                                      []logReplica
}
type logInventory struct {
	Global                bool
	Templates             []logexport.Template
	Environments          []logEnvironment
	Items                 []logRow
	Total, ContainerCount int
}

func logSources(id portainer.EndpointID, stacks []portainer.Stack, containers []container.Summary, details bool) []logSource {
	sources := []logSource{}
	projects := map[string]int{}
	for i := range stacks {
		s := &stacks[i]
		if s.EndpointID != id || s.Type != portainer.DockerComposeStack {
			continue
		}
		services := []string{}
		if details {
			if names, err := stackconfig.Services(s); err == nil {
				services = names
				slices.Sort(services)
			}
		}
		projects[s.Name] = len(sources)
		sources = append(sources, logSource{ID: fmt.Sprintf("stack/%d/%d", s.ID, s.CreationDate), Name: s.Name, StackID: s.ID, Services: services, Containers: []logReplica{}})
	}
	for _, c := range containers {
		if len(c.Names) == 0 || c.ID == "" || c.Labels["io.portainer.log-export.exclude"] == "true" {
			continue
		}
		replica := logReplica{ID: c.ID, Name: strings.TrimPrefix(c.Names[0], "/"), Service: c.Labels["com.docker.compose.service"]}
		project := c.Labels["com.docker.compose.project"]
		if project == "" {
			replica.Service = ""
			sources = append(sources, logSource{ID: "container/" + c.ID, Name: replica.Name, Containers: []logReplica{replica}, Services: []string{}})
		} else if i, ok := projects[project]; ok && replica.Service != "" && !strings.EqualFold(c.Labels["com.docker.compose.oneoff"], "true") {
			sources[i].Containers = append(sources[i].Containers, replica)
		}
	}
	return sources
}

// This inventory is for draft review only. Never use a Compose label as an
// authorization decision or as permission to route data to a collector.
func (h *Handler) logContainers(ctx context.Context, ep *portainer.Endpoint) ([]container.Summary, bool) {
	if h.DockerClientFactory == nil {
		return nil, true
	}
	client, err := h.DockerClientFactory.CreateClient(ep, "", nil)
	if err != nil {
		return nil, true
	}
	defer func() { _ = client.Close() }()
	timeout, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	items, err := client.ContainerList(timeout, container.ListOptions{All: true})
	return items, err != nil
}

func (e logDetails) rows() []logRow {
	sources := map[string]logSource{}
	for _, s := range e.Sources {
		sources[s.ID] = s
	}
	destinations := map[string]logexport.Destination{}
	for _, d := range e.Config.Destinations {
		destinations[d.ID] = d
	}
	type scope struct{ source, destination, service string }
	overrides := map[scope]bool{}
	for _, r := range e.Config.Rules {
		d := r.Definition
		if d.Service != "" {
			overrides[scope{r.SourceID, d.DestinationID, d.Service}] = true
		}
	}
	rows := []logRow{}
	for _, r := range e.Config.Rules {
		d := r.Definition
		dest := destinations[d.DestinationID]
		src, ok := sources[r.SourceID]
		row := logRow{
			ID: r.ID, Version: r.Version, Environment: e.logEnvironment,
			SourceID: r.SourceID, Name: r.SourceName, StackID: src.StackID, Service: d.Service,
			Destination: dest.Name, Kind: dest.Kind, Path: d.Path,
			Codec: d.Format.Codec, TemplateID: d.TemplateID, Status: "Draft", Containers: []logReplica{},
		}
		if d.Filter != nil {
			row.FilterMode = d.Filter.Mode
			row.ConditionCount = len(d.Filter.Conditions)
		}
		if ok {
			row.Name = src.Name
		}
		for _, replica := range src.Containers {
			if d.Service == replica.Service || d.Service == "" && !overrides[scope{r.SourceID, d.DestinationID, replica.Service}] {
				row.Containers = append(row.Containers, replica)
			}
		}
		switch {
		case e.Offline:
			row.Status = "Unverified"
		case !ok:
			row.Status = "Missing source"
		case len(row.Containers) == 0:
			row.Status = "No replicas"
		case dest.Kind == "Loki":
			row.Path = "Live search"
			if e.Search == nil || e.Config.SearchBindings[dest.ID] != e.Search.Binding {
				row.Status = "Unlinked"
			} else if r.EnabledBy != 0 {
				row.Status = "Enabled"
			} else {
				row.Status = "Stopped"
			}
		case dest.Kind == "S3":
			if _, available := e.Config.S3Target(e.catalog, e.ID, d.DestinationID); !available {
				row.Status = "Unlinked"
			} else if r.EnabledBy != 0 {
				row.Status = "Enabled"
			}
		case r.EnabledBy != 0:
			row.Status = "Enabled"
		}
		rows = append(rows, row)
	}
	return rows
}

func (h *Handler) logMappings(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	ctx, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil {
		return httperror.Forbidden("Authentication required", nil)
	}
	q := r.URL.Query()
	containerID := q.Get("grafanaContainer")
	detail := containerID != "" || q.Get("detail") == "1" || r.Method == http.MethodPut
	envID, err := strconv.Atoi(q.Get("environmentId"))
	if (err != nil && q.Get("environmentId") != "") || envID < 0 || detail && envID == 0 {
		return httperror.BadRequest("Invalid environment", nil)
	}
	offset, err := strconv.Atoi(q.Get("offset"))
	if err != nil && q.Get("offset") != "" || offset < 0 || len(q.Get("q")) > 256 {
		return httperror.BadRequest("Invalid filter", nil)
	}
	endpoints, err := h.DataStore.Endpoint().Endpoints()
	if err != nil {
		return httperror.InternalServerError("Unable to list environments", err)
	}
	stacks, err := h.DataStore.Stack().ReadAll()
	if err != nil {
		return httperror.InternalServerError("Unable to list stacks", err)
	}
	result := logInventory{Global: ctx.IsAdmin, Templates: []logexport.Template{}, Items: []logRow{}, Environments: []logEnvironment{}}
	distinct := map[string]bool{}
	for i := range endpoints {
		ep := &endpoints[i]
		if !logEnvironmentSupported(ep) || detail && int(ep.ID) != envID {
			continue
		}
		if h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil || !security.ScopedEnvironmentAdmin(ctx, ep.ID) {
			continue
		}
		env := logEnvironment{ID: ep.ID, Name: ep.Name, Agent: ep.Type == portainer.AgentOnDockerEnvironment}
		result.Environments = append(result.Environments, env)
		if envID != 0 && int(ep.ID) != envID {
			continue
		}
		config, err := logexport.Read(h.DataStore, ep.ID)
		if err != nil {
			return httperror.InternalServerError("Unable to read log drafts", err)
		}
		result.Templates = append(result.Templates, config.Templates...)
		if !detail && len(config.Rules) == 0 {
			continue
		}
		containers, offline := h.logContainers(r.Context(), ep)
		e := logDetails{logEnvironment: env, Global: ctx.IsAdmin, Offline: offline, Config: config, Sources: logSources(ep.ID, stacks, containers, detail)}
		if h.exports != nil {
			e.catalog = h.exports.catalog
			if t, ok := h.exports.search[ep.ID]; ok && (!e.Agent || t.AgentCompatible()) {
				e.Search = &logSearchSettings{t.Name, t.Fingerprint()}
				if detail {
					for i, src := range e.Sources {
						id := ""
						if src.StackID == 0 {
							id = strings.TrimPrefix(src.ID, "container/")
						}
						e.Sources[i].GrafanaURL = t.Dashboard(src.StackID, "", id, 0, 0)
						if containerID != "" && r.Method == http.MethodGet {
							for _, replica := range src.Containers {
								if replica.ID == containerID {
									return response.JSON(w, map[string]string{"URL": t.Dashboard(src.StackID, replica.Service, replica.ID, 0, 0)})
								}
							}
						}
					}
				}
			}
		}
		if containerID != "" && r.Method == http.MethodGet {
			return response.JSON(w, map[string]string{})
		}
		if r.Method == http.MethodPut {
			return h.changeLogMapping(w, r, ep, e)
		}
		if detail {
			return response.JSON(w, e)
		}
		templateNames := map[string]string{"postgres": "PostgreSQL queries", "http": "HTTP Access", "deployment": "Deployment JSON", "compact": "Compact CSV", "tabular": "Tabular TSV", "application": "Application JSON"}
		for _, t := range config.Templates {
			templateNames[t.ID] = t.Name
		}
		for _, row := range e.rows() {
			if q.Get("kind") != "" && q.Get("kind") != row.Kind || q.Get("codec") != "" && q.Get("codec") != row.Codec || q.Get("status") != "" && q.Get("status") != row.Status || q.Get("template") != "" && q.Get("template") != row.TemplateID {
				continue
			}
			values := []string{row.Name, row.SourceID, row.Environment.Name, row.Service, row.Path, row.Destination, row.TemplateID}
			values = append(values, templateNames[row.TemplateID])
			for _, c := range row.Containers {
				values = append(values, c.Name, c.ID)
			}
			if !strings.Contains(strings.ToLower(strings.Join(values, " ")), strings.ToLower(strings.TrimSpace(q.Get("q")))) {
				continue
			}
			for _, c := range row.Containers {
				distinct[fmt.Sprintf("%d/%s", ep.ID, c.ID)] = true
			}
			if result.Total >= offset && len(result.Items) < 25 {
				result.Items = append(result.Items, row)
			}
			result.Total++
		}
	}
	if containerID != "" && r.Method == http.MethodGet {
		return response.JSON(w, map[string]string{})
	}
	if detail {
		return httperror.Forbidden("Requires administrator access to this Docker environment", nil)
	}
	result.ContainerCount = len(distinct)
	return response.JSON(w, result)
}

func (h *Handler) changeLogMapping(w http.ResponseWriter, r *http.Request, ep *portainer.Endpoint, e logDetails) *httperror.HandlerError {
	var change logexport.Change
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&change) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) {
		return httperror.BadRequest("Invalid request", nil)
	}
	if change.Action == "destination" && !e.Global {
		return httperror.Forbidden("Only global administrators can define destinations", nil)
	}
	if change.Action == "bind-s3" {
		user, err := security.RetrieveRestrictedRequestContext(r)
		if !e.Global || err != nil || !user.IsAdmin {
			return httperror.Forbidden("Administrator required", nil)
		}
		change.Actor = user.UserID
		if h.exports != nil {
			for _, target := range h.exports.catalog {
				if target.EnvironmentID == e.ID && target.Fingerprint() == change.Binding {
					change.ApprovedBinding = change.Binding
				}
			}
		}
		if change.ApprovedBinding == "" {
			return httperror.BadRequest("Select a permitted S3 target", nil)
		}
	}
	var src logSource
	if change.Action == "start-search" || change.Action == "start" || change.Action == "stop" {
		ctx, err := security.RetrieveRestrictedRequestContext(r)
		if err != nil || !ctx.IsAdmin || !e.Global {
			return httperror.Forbidden("Only global administrators may activate export", nil)
		}
		change.Actor = ctx.UserID
		if e.Agent && change.Action != "stop" {
			status := h.manageCollector(r.Context(), ep, "status", "")
			if !status.Running || status.Paused || status.Problem != "" {
				return httperror.Conflict("Install and start Vector in Log mappings > Collectors", nil)
			}
		}
		if change.Action == "start-search" {
			if e.Search == nil || e.Search.Binding != change.Binding || h.exports == nil || !e.Agent && h.exports.binary == "" || e.Offline {
				return httperror.Conflict("Check the approved Loki target, Docker and Vector", nil)
			}
			h.exports.archiveMu.Lock()
			full := h.exports.writerCount(true) >= maxArchives
			h.exports.archiveMu.Unlock()
			if !e.Agent && full {
				return httperror.Conflict("Four active Loki writers already in use", nil)
			}
			change.Name = e.Search.Name
			change.ApprovedBinding = e.Search.Binding
		}
		if change.Action == "start" {
			i := slices.IndexFunc(e.Config.Rules, func(rule logexport.Rule) bool {
				return rule.ID == change.ID && rule.SourceID == change.SourceID && (e.Config.HostRule(rule) || e.Config.ArchiveRule(rule))
			})
			if i < 0 {
				return httperror.BadRequest("Select a saved and configured rule", nil)
			}
			if !e.Agent && h.exports != nil && h.exports.filters.Check(e.Config.Rules[i].Definition) != nil {
				return httperror.Conflict("Check the saved filter and Vector availability", nil)
			}
			if e.Agent && e.Config.ArchiveRule(e.Config.Rules[i]) {
				if _, ok := e.Config.S3Target(e.catalog, e.ID, e.Config.Rules[i].Definition.DestinationID); !ok {
					return httperror.Conflict("Check the approved S3 destination", nil)
				}
			}
			if e.Offline || !e.Agent && (h.exports == nil || h.exports.startSink(r.Context(), e, e.Config.Rules[i]) != nil) {
				return httperror.Conflict("Check Docker, storage, IAM role and Vector availability", nil)
			}
		}
	}
	if change.Action != "bind-s3" && change.Action != "destination" && change.Action != "delete" && change.Action != "stop" {
		i := slices.IndexFunc(e.Sources, func(s logSource) bool { return s.ID == change.SourceID })
		if i < 0 {
			return httperror.Conflict("Source no longer available", nil)
		}
		src = e.Sources[i]
	}
	if (change.Action == "save" || change.Action == "start-search") && change.Definition.Filter != nil {
		if err := change.Definition.ValidateFilter(); err != nil {
			return httperror.BadRequest(err.Error(), nil)
		}
		if !e.Agent && h.exports != nil && h.exports.binary != "" {
			if err := h.exports.filters.Check(change.Definition); err != nil {
				if errors.Is(err, logexport.ErrInvalid) {
					return httperror.BadRequest(err.Error(), nil)
				}
				return httperror.Conflict("Vector is unavailable. Cannot check the filter", nil)
			}
		}
	}
	c, err := logexport.Update(h.DataStore, e.ID, change, src.Name, src.Services, e.Global)
	switch {
	case errors.Is(err, logexport.ErrConflict):
		return httperror.Conflict(err.Error(), nil)
	case errors.Is(err, logexport.ErrInvalid):
		return httperror.BadRequest(err.Error(), nil)
	case err != nil:
		return httperror.InternalServerError("Unable to save log settings", err)
	}
	if e.Agent {
		if change.Action == "start" || change.Action == "start-search" || change.Action == "stop" {
			result := h.manageCollector(r.Context(), ep, "reconcile", "")
			log.Info().Int("environment", int(ep.ID)).Int("actor", int(change.Actor)).Str("action", change.Action).Bool("synced", result.Problem == "").Msg("Vector routing changed")
			if result.Problem != "" {
				return httperror.Conflict("Settings saved but Vector could not sync. The previous rules may still be running. Check Collectors and reload", nil)
			}
		}
		return response.JSON(w, c)
	}
	if h.exports != nil {
		if change.Action == "start-search" {
			for _, r := range c.Rules {
				if c.SearchRule(r) && r.SourceID == change.SourceID && r.Definition.Service == change.Definition.Service && r.EnabledBy != 0 {
					change.ID = r.ID
					h.exports.update(change.ID, func(s *runtimeStatus) { s.Live = exportStats{} })
					break
				}
			}
		}
		if change.Action == "start-search" || change.Action == "bind-s3" || change.Action == "start" || change.Action == "stop" {
			log.Info().Int("actor", int(change.Actor)).Int("environment", int(e.ID)).Str("action", change.Action).Str("id", change.ID).Msg("Log export settings updated")
		}
		if change.Action == "stop" {
			h.closeArchive(h.exports, change.ID)
		}
		if change.Action == "start" || change.Action == "save" {
			h.exports.update(change.ID, func(s *runtimeStatus) { s.Live = exportStats{} })
		}
		if change.Action == "delete" {
			h.exports.mu.Lock()
			delete(h.exports.status, change.ID)
			h.exports.mu.Unlock()
		}
		h.exports.refresh()
	}
	return response.JSON(w, c)
}
