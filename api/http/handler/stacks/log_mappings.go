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
	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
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

// Explicit replica selection must belong to this exact stack and service.
// A stale selection is never resolved by name or treated as "all".
func (s logSource) containsSelection(d logexport.Definition) bool {
	if len(d.ContainerIDs) == 0 {
		return true
	}
	if s.StackID == 0 || len(d.ContainerIDs) > logexport.MaxElasticContainers {
		return false
	}
	for _, id := range d.ContainerIDs {
		if !slices.ContainsFunc(s.Containers, func(replica logReplica) bool {
			return replica.ID == id && (d.Service == "" || d.Service == replica.Service)
		}) {
			return false
		}
	}
	return true
}

type logEnvironment struct {
	Edge              bool `json:",omitempty"`
	SharedHost        bool `json:",omitempty"`
	Agent             bool `json:",omitempty"`
	CollectorEligible bool `json:",omitempty"`
	Managed           bool `json:",omitempty"`
	ID                portainer.EndpointID
	Name              string
}
type logSearchSettings struct{ Name, Binding string }
type logDetails struct {
	running       map[string]bool
	applied       map[string]bool
	pendingStops  []string
	syncState     string
	Elasticsearch *logSearchSettings `json:",omitempty"`
	Search        *logSearchSettings `json:",omitempty"`
	catalog       []logexport.S3Target
	logEnvironment
	Global, Offline bool
	Sources         []logSource
	Config          logexport.Config
}
type logRow struct {
	ArchiveVersions                                                                 []archiveVersion `json:",omitempty"`
	SyncState                                                                       string           `json:",omitempty"`
	Enabled                                                                         bool
	ConfigVersion                                                                   int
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
	return h.logContainersWithClient(ctx, nil, ep)
}

func (h *Handler) logContainersWithClient(ctx context.Context, d *client.Client, ep *portainer.Endpoint) ([]container.Summary, bool) {
	if d != nil {
		items, err := d.ContainerList(ctx, container.ListOptions{All: true})
		return items, err != nil
	}
	if h.DockerClientFactory == nil {
		return nil, true
	}
	cli, err := h.DockerClientFactory.CreateClient(ep, "", nil)
	if err != nil {
		return nil, true
	}
	defer func() { _ = cli.Close() }()
	timeout, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	items, err := cli.ContainerList(timeout, container.ListOptions{All: true})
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
	active := map[scope]bool{}
	for _, r := range e.Config.Rules {
		d := r.Definition
		if d.Service != "" {
			k := scope{r.SourceID, d.DestinationID, d.Service}
			overrides[k] = true
			if r.EnabledBy != 0 {
				active[k] = true
			}
		}
	}
	rows := []logRow{}
	for _, r := range e.Config.Rules {
		d := r.Definition
		dest := destinations[d.DestinationID]
		src, ok := sources[r.SourceID]
		row := logRow{
			SyncState: e.syncState, ID: r.ID, Version: r.Version, Enabled: r.EnabledBy != 0, ConfigVersion: e.Config.Version, Environment: e.logEnvironment,
			SourceID: r.SourceID, Name: r.SourceName, StackID: src.StackID, Service: d.Service,
			Destination: dest.Name, Kind: dest.Kind, Path: d.Path,
			Codec: d.Format.Codec, TemplateID: d.TemplateID, Status: "Draft", Containers: []logReplica{},
		}
		if e.Global && !e.Edge {
			row.ArchiveVersions = archiveVersions(e.Config, r)
		}
		if d.Filter != nil {
			row.FilterMode = d.Filter.Mode
			row.ConditionCount = len(d.Filter.Conditions)
		}
		if ok {
			row.Name = src.Name
		}
		effective := overrides
		if r.EnabledBy != 0 {
			effective = active
		}
		for _, replica := range src.Containers {
			if !d.IncludesContainer(replica.ID) {
				continue
			}
			if d.Service == replica.Service || d.Service == "" && !effective[scope{r.SourceID, d.DestinationID, replica.Service}] {
				row.Containers = append(row.Containers, replica)
			}
		}
		switch {
		case slices.Contains(e.pendingStops, r.ID):
			row.Status = "Pending stop"
		case e.Offline:
			row.Status = "Unverified"
		case !ok:
			row.Status = "Missing source"
		case len(row.Containers) == 0:
			row.Status = "No replicas"
		case dest.Kind == "Loki" || dest.Kind == logexport.ElasticKind:
			row.Path = "Live search"
			settings := e.Search
			if dest.Kind == logexport.ElasticKind {
				settings = e.Elasticsearch
				row.Path = "Elasticsearch"
			}
			if settings == nil || e.Config.SearchBindings[dest.ID] != settings.Binding {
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
		if row.Status == "Enabled" && e.running != nil {
			row.Status = e.routingStatus(r, row.Containers)
		}
		rows = append(rows, row)
	}
	return rows
}

// Compare the current candidates against the last acknowledged route set.
// Stopped replicas remain available to historical exports. Inventory never
// grants routing permission or rebinds standalone rules by container name.
func (e logDetails) routingStatus(rule logexport.Rule, replicas []logReplica) string {
	prefix := fmt.Sprintf("%s/%d/", rule.ID, rule.EnabledAt)
	desired, matched, applied := 0, 0, 0
	for _, r := range replicas {
		if e.running[r.ID] {
			desired++
			if e.applied[prefix+r.ID] {
				matched++
			}
		}
	}
	if desired == 0 {
		return "Source unavailable"
	}
	if e.applied != nil {
		for key := range e.applied {
			if strings.HasPrefix(key, prefix) {
				applied++
			}
		}
		if desired != matched || applied != matched {
			return "Mapping outdated"
		}
	}
	return "Enabled"
}

// @id LogMappings
// @summary List authorized log mappings
// @description Requires administration rights on the requested environment.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId query int false "Docker environment ID"
// @param detail query int false "Set 1 with environmentId for settings and sources"
// @param grafanaContainer query string false "Return only the Grafana URL for this container"
// @param offset query int false "Number of rows to skip, page size 25"
// @param q query string false "Inventory filter"
// @param kind query string false "Inventory filter"
// @param codec query string false "Inventory filter"
// @param template query string false "Inventory filter"
// @param status query string false "Inventory filter"
// @success 200 {object} logMappingViews "Success"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings [get]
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
		if !h.logEnvironmentAvailable(ep) || detail && int(ep.ID) != envID {
			continue
		}
		if h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
			continue
		}
		scoped := ctx.Access != nil && ctx.Access.Domain != nil && ctx.RoleEndpointID == ep.ID && r.Method == http.MethodGet && ctx.Access.AllowsFeature("vector.view")
		if !security.ScopedEnvironmentAdmin(ctx, ep.ID) && !scoped {
			continue
		}
		env := logEnvironment{ID: ep.ID, Name: ep.Name, Agent: logAgent(ep), Edge: ep.Type == portainer.EdgeAgentOnDockerEnvironment}
		reg, err := h.registration(ep.ID)
		if err != nil {
			return httperror.InternalServerError("Cannot verify collector", err)
		}
		registered := reg.ContainerID != ""
		env.Managed = env.Agent || registered
		env.SharedHost = h.localReady(reg)
		env.CollectorEligible = ctx.IsAdmin && (env.Managed || pilotCollector(ep.ID))
		result.Environments = append(result.Environments, env)
		if envID != 0 && int(ep.ID) != envID {
			continue
		}
		config, err := logexport.Read(h.DataStore, ep.ID)
		if err != nil {
			return httperror.InternalServerError("Unable to read log drafts", err)
		}
		if !scoped {
			result.Templates = append(result.Templates, config.Templates...)
		}
		if !detail && len(config.Rules) == 0 {
			continue
		}
		containers, offline := h.logContainers(r.Context(), ep)
		if reg.External != nil {
			containers = slices.DeleteFunc(containers, func(c container.Summary) bool { return c.ID == reg.ContainerID })
		}
		e := logDetails{logEnvironment: env, Global: ctx.IsAdmin, Offline: offline, Config: config, Sources: logSources(ep.ID, stacks, containers, detail)}
		if scoped {
			e.limitLogInventory(ctx.Access, stacks)
			result.Templates = append(result.Templates, e.Config.Templates...)
		}
		if t, ok := reg.ElasticsearchTarget(ep.ID, h.elasticCatalog()); !scoped && ok && e.Managed && reg.LocalExportRoot == "" {
			e.Elasticsearch = &logSearchSettings{t.Name, t.Fingerprint()}
		}
		if h.exports != nil && !scoped {
			e.catalog = h.exports.catalog
			if t, ok := h.exports.search[ep.ID]; ok && reg.LocalExportRoot == "" && (!e.Managed || t.AgentCompatible()) {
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
			if scoped {
				e.Config.S3Bindings = nil
				e.Config.SearchBindings = nil
			}
			return response.JSON(w, e)
		}
		e.running = make(map[string]bool, len(containers))
		for _, item := range containers {
			e.running[item.ID] = item.State == "running"
		}
		if registered {
			reg, err := h.registration(ep.ID)
			if err != nil {
				return httperror.InternalServerError("Cannot verify pending stops", err)
			}
			e.pendingStops = reg.StoppingRules
			e.syncState = reg.SyncState
			if reg.HotReload && reg.AppliedRevision != 0 && !reg.Paused && !reg.QuotaSuspended {
				e.applied = make(map[string]bool, len(reg.ActiveRoutes))
				for _, key := range reg.ActiveRoutes {
					e.applied[key] = true
				}
			}
			if offline {
				e.syncState = "Offline"
			}
		}
		templateNames := map[string]string{"raw-text": "Raw text", "container-archive": "Container archive JSON", "haproxy": "HAProxy access", "access": "Nginx / Apache access", "postgres": "PostgreSQL queries", "http": "HTTP Access", "deployment": "Deployment JSON", "compact": "Compact CSV", "tabular": "Tabular TSV", "application": "Application JSON"}
		for _, t := range config.Templates {
			templateNames[t.ID] = t.Name
		}
		for _, row := range e.rows() {
			if scoped && !e.Edge && allowsLogSource(ctx.Access, logSourceTarget(ep.ID, stacks, row.SourceID, row.Service), "archive.view") {
				idx := slices.IndexFunc(e.Config.Rules, func(rule logexport.Rule) bool { return rule.ID == row.ID })
				if idx >= 0 {
					row.ArchiveVersions = archiveVersions(e.Config, e.Config.Rules[idx])
				}
			}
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
	trace.Enrich(r.Context(), func(entry *audit.Event) {
		entry.EnvironmentID = int(ep.ID)
		switch change.Action {
		case "destination", "bind-s3", "save", "start", "start-search", "stop", "delete":
			entry.Action = "log.mapping." + change.Action
		}
	})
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
		if e.Managed && change.Action != "stop" {
			status := h.manageCollector(r.Context(), ep, "status", "")
			if !status.Running || status.Paused || status.Problem != "" {
				return httperror.Conflict("Install and start Vector in Log mappings > Collectors", nil)
			}
		}
		if change.Action == "start-search" {
			settings := e.Search
			if change.Kind == logexport.ElasticKind {
				settings = e.Elasticsearch
			}
			if settings == nil || settings.Binding != change.Binding || !e.Managed && (h.exports == nil || h.exports.binary == "") || e.Offline {
				return httperror.Conflict("Check the approved search target, Docker and Vector", nil)
			}
			if !e.Managed {
				h.exports.archiveMu.Lock()
				full := h.exports.writerCount(true) >= maxArchives
				h.exports.archiveMu.Unlock()
				if full {
					return httperror.Conflict("Four active Loki writers already in use", nil)
				}
			}
			change.Name = settings.Name
			change.ApprovedBinding = settings.Binding
		}
		if change.Action == "start" {
			i := slices.IndexFunc(e.Config.Rules, func(rule logexport.Rule) bool {
				return rule.ID == change.ID && rule.SourceID == change.SourceID && (e.Config.HostRule(rule) || e.Config.ArchiveRule(rule))
			})
			if i < 0 {
				return httperror.BadRequest("Select a saved and configured rule", nil)
			}
			if !e.Managed && h.exports != nil && h.exports.filters.Check(e.Config.Rules[i].Definition) != nil {
				return httperror.Conflict("Check the saved filter and Vector availability", nil)
			}
			if e.Managed && e.Config.ArchiveRule(e.Config.Rules[i]) {
				if _, ok := e.Config.S3Target(e.catalog, e.ID, e.Config.Rules[i].Definition.DestinationID); !ok {
					return httperror.Conflict("Check the approved S3 destination", nil)
				}
			}
			if e.Offline || !e.Managed && (h.exports == nil || h.exports.startSink(r.Context(), e, e.Config.Rules[i]) != nil) {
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
		if change.Action == "start-search" && !src.containsSelection(change.Definition) {
			return httperror.BadRequest(fmt.Sprintf("Select up to %d existing containers in the chosen stack and service", logexport.MaxElasticContainers), nil)
		}
	}
	if (change.Action == "save" || change.Action == "start-search") && change.Definition.Filter != nil {
		if err := change.Definition.ValidateFilter(); err != nil {
			return httperror.BadRequest(err.Error(), nil)
		}
		if change.Version != e.Config.Version {
			return httperror.Conflict(logexport.ErrConflict.Error(), nil)
		}
		if !e.Managed && h.exports != nil && h.exports.binary != "" {
			if err := h.exports.filters.Check(change.Definition); err != nil {
				if errors.Is(err, logexport.ErrInvalid) {
					return httperror.BadRequest(err.Error(), nil)
				}
				return httperror.Conflict("Vector is unavailable. Cannot check the filter", nil)
			}
		}
	}
	commitCtx, cancelCommit := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancelCommit()
	saved, err := h.commitLogChange(commitCtx, ep, e, change, src)
	switch {
	case errors.Is(err, logexport.ErrConflict):
		return httperror.Conflict(err.Error(), nil)
	case errors.Is(err, logexport.ErrInvalid):
		return httperror.BadRequest(err.Error(), nil)
	case err != nil:
		return httperror.InternalServerError("Unable to save log settings", err)
	}
	c := saved.Config
	if e.Managed {
		if h.exports != nil && change.Action == "delete" && change.ID != "" {
			h.exports.mu.Lock()
			delete(h.exports.status, change.ID)
			h.exports.mu.Unlock()
		}
		if saved.Operation != nil {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 25*time.Second)
			defer cancel()
			result := h.manageCollector(ctx, ep, "reconcile", "")
			confirmed := routingConfirmed(result, *saved.Operation, change.Action)
			log.Info().Int("environment", int(ep.ID)).Int("actor", int(change.Actor)).Str("action", change.Action).Bool("confirmed", confirmed).Msg("Vector routing changed")
			if r.URL.Query().Get("track") == "true" {
				if !confirmed {
					w.Header().Set("Retry-After", "4")
					return response.JSONWithStatus(w, saved, http.StatusAccepted)
				}
				return response.JSON(w, saved)
			}
			if !confirmed {
				return httperror.Conflict("Settings saved but Vector could not sync. The previous rules may still be running. Check Collectors and reload", nil)
			}
		}
		return response.JSON(w, c)
	}
	if h.exports != nil {
		if change.Action == "start-search" {
			for _, r := range c.Rules {
				if c.SearchRule(r) && c.ElasticRule(r) == (change.Kind == logexport.ElasticKind) && r.SourceID == change.SourceID && r.Definition.Service == change.Definition.Service && r.EnabledBy != 0 {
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
			h.exports.supervisor.Lock()
			h.closeArchive(h.exports, change.ID)
			h.exports.supervisor.Unlock()
		}
		if (change.Action == "start" || change.Action == "save") && change.ID != "" {
			h.exports.update(change.ID, func(s *runtimeStatus) { s.Live = exportStats{} })
		}
		if change.Action == "delete" && change.ID != "" {
			h.exports.mu.Lock()
			delete(h.exports.status, change.ID)
			h.exports.mu.Unlock()
		}
		h.exports.refresh()
	}
	return response.JSON(w, c)
}

// Serialize the final mode check and commit with install/remove. A request
// prepared on the legacy path cannot activate a second writer after adoption.
func (h *Handler) commitLogChange(ctx context.Context, ep *portainer.Endpoint, e logDetails, change logexport.Change, src logSource) (logexport.ChangeResult, error) {
	lock := h.collectorLock(e.ID)
	lock.Lock()
	defer lock.Unlock()
	reg, err := h.registration(e.ID)
	if err != nil {
		return logexport.ChangeResult{}, err
	}
	if _, daily := reg.DailyWorkers[change.ID]; daily && (change.Action == "save" || change.Action == "delete") {
		return logexport.ChangeResult{}, fmt.Errorf("%w: disable scheduled daily files before changing this Host rule", logexport.ErrInvalid)
	}
	if reg.ImageChange != nil || (e.Agent || reg.ContainerID != "") != e.Managed {
		return logexport.ChangeResult{}, logexport.ErrConflict
	}
	if !e.Managed && (change.Action == "start" || change.Action == "start-search") {
		unlock, err := h.legacyStartLock(ctx, ep)
		if err != nil {
			return logexport.ChangeResult{}, err
		}
		defer unlock()
	}
	if e.Managed && (change.Action == "start" || change.Action == "start-search") {
		if reg.LocalExportRoot != "" {
			if !h.localReady(reg) || reg.QuotaSuspended || reg.Migration == localDraining || change.Action == "start-search" || !slices.ContainsFunc(e.Config.Rules, func(r logexport.Rule) bool { return r.ID == change.ID && e.Config.HostRule(r) }) {
				return logexport.ChangeResult{}, fmt.Errorf("%w: migrated collectors require available Host storage and Host rules", logexport.ErrInvalid)
			}
		}
		if !e.Global || reg.ContainerID == "" || reg.Paused || reg.PendingStop {
			return logexport.ChangeResult{}, logexport.ErrConflict
		}
		if change.Action == "start-search" && change.Kind == logexport.ElasticKind {
			t, ok := reg.ElasticsearchTarget(ep.ID, h.elasticCatalog())
			if !ok || t.Fingerprint() != change.Binding {
				return logexport.ChangeResult{}, logexport.ErrConflict
			}
		}
		c, err := logexport.PreviewActivation(h.DataStore, e.ID, change, src.Name, src.Services)
		if err != nil {
			return logexport.ChangeResult{}, err
		}
		d, err := h.DockerClientFactory.CreateClient(ep, "", nil)
		if err != nil {
			return logexport.ChangeResult{}, logexport.ErrConflict
		}
		defer func() { _ = d.Close() }()
		info, err := d.Info(ctx)
		if err != nil || info.ID != reg.HostID {
			return logexport.ChangeResult{}, logexport.ErrConflict
		}
		routes, err := h.collectorRoutes(ctx, d, ep, c)
		if err != nil {
			return logexport.ChangeResult{}, logexport.ErrConflict
		}
		if len(routes) > 32 {
			return logexport.ChangeResult{}, fmt.Errorf("%w: more than 32 replica routes", logexport.ErrInvalid)
		}
		candidate, err := logexport.CollectorConfig(routes)
		if err == nil {
			_, err = logexport.WithAcknowledgement(candidate, ^uint64(0), "00000000-0000-0000-0000-000000000000")
		}
		if err != nil {
			return logexport.ChangeResult{}, fmt.Errorf("%w: cannot compile collector routes", logexport.ErrInvalid)
		}
		var regexRules []logexport.Rule
		for _, r := range c.Rules {
			if r.EnabledBy == 0 || r.SourceID != change.SourceID || r.Definition.Filter == nil {
				continue
			}
			if change.Action == "start" && r.ID != change.ID || change.Action == "start-search" && !c.SearchRule(r) {
				continue
			}
			if !slices.ContainsFunc(r.Definition.Filter.Conditions, func(c logexport.Condition) bool { return c.Operator == "regex" }) {
				continue
			}
			regexRules = append(regexRules, r)
		}
		if len(regexRules) > 0 {
			if err := stageCollector(ctx, d, reg, nil, regexRules); err != nil {
				if errors.Is(err, logexport.ErrInvalid) {
					return logexport.ChangeResult{}, err
				}
				return logexport.ChangeResult{}, logexport.ErrConflict
			}
		}
	}
	return logexport.UpdateWithReceipt(h.DataStore, e.ID, change, src.Name, src.Services, e.Global)
}

func routingConfirmed(s collectorStatus, req logexport.RoutingRequest, action string) bool {
	if s.Request == nil || *s.Request != req || s.Problem != "" || s.PendingStop {
		return false
	}
	if action == "stop" && s.Paused && (!s.Running || s.External != nil && externalIdle(s)) && s.SyncState == "Paused" {
		return true
	}
	return s.Running && s.SyncState == "Synced" && s.AppliedRevision == s.DesiredRevision && s.AppliedRevision >= req.Revision
}
