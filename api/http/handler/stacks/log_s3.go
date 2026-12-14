package stacks

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

const maxArchives = 4

type archiveWorker struct {
	buffer logexport.DiskBuffer
	search bool
	*logexport.Archive
	actor       portainer.UserID
	environment portainer.EndpointID
	activation  int64
	binding     string
}
type catalogItem struct {
	logexport.S3Target
	Binding string
}

type logCatalog struct {
	Agent        bool
	Managed      bool
	Version      int
	Targets      []catalogItem
	Destinations []logexport.Destination
	Bindings     map[string]string `extensions:"x-nullable"`
	Active       map[string]bool
}

// @id LogS3Catalog
// @summary List approved S3 targets and bindings
// @description Global administrator.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId query int true "Docker environment ID"
// @success 200 {object} logCatalog "Success"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings/s3 [get]
func (h *Handler) logS3API(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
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
	if err != nil || !h.logEnvironmentAvailable(ep) || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Docker access required", nil)
	}
	c, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil {
		return httperror.InternalServerError("Cannot read log destinations", err)
	}
	var catalog []logexport.S3Target
	if h.exports != nil {
		catalog = h.exports.catalog
	}
	registered, err := logexport.HasCollector(h.DataStore, ep.ID)
	if err != nil {
		return httperror.InternalServerError("Cannot verify collector", err)
	}
	if r.Method == http.MethodGet {
		data := logCatalog{logAgent(ep), registered, c.Version, []catalogItem{}, []logexport.Destination{}, c.S3Bindings, map[string]bool{}}
		for _, t := range catalog {
			if t.EnvironmentID == ep.ID {
				data.Targets = append(data.Targets, catalogItem{t.WithDefaults(), t.Fingerprint()})
			}
		}
		for _, d := range c.Destinations {
			if d.Kind == "S3" {
				data.Destinations = append(data.Destinations, d)
			}
		}
		for _, rule := range c.Rules {
			if rule.EnabledBy != 0 {
				data.Active[rule.Definition.DestinationID] = true
			}
		}
		return response.JSON(w, data)
	}
	if logAgent(ep) || registered {
		return httperror.BadRequest("Inspect the bucket using the Docker host IAM role", nil)
	}
	dest := r.URL.Query().Get("destinationId")
	target, ok := c.S3Target(catalog, ep.ID, dest)
	if !ok {
		return httperror.BadRequest("Select a configured S3 destination", nil)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	client, err := target.Client(ctx)
	if err != nil {
		return httperror.Conflict("Unable to load the server IAM role", nil)
	}
	return response.JSON(w, target.Inspect(ctx, client, dest))
}

func (rt *logRuntime) startSink(ctx context.Context, e logDetails, rule logexport.Rule) error {
	if e.Config.HostRule(rule) {
		return rt.host.Start()
	}
	t, ok := e.Config.S3Target(rt.catalog, e.ID, rule.Definition.DestinationID)
	if !ok || rt.binary == "" {
		return logexport.ErrStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if _, err := t.Client(ctx); err != nil {
		return err
	}
	rt.archiveMu.Lock()
	defer rt.archiveMu.Unlock()
	if rt.writerCount(false) >= maxArchives {
		return logexport.ErrLimit
	}
	return nil
}

func (rt *logRuntime) writerCount(search bool) int {
	n := 0
	for _, a := range rt.archives {
		if a.search == search {
			n++
		}
	}
	return n
}

// Only the reader supervisor creates workers. A rule activation has a single
// writer even when multiple containers contribute to the same partition.
func (rt *logRuntime) writer(t exportTarget) (*logexport.Archive, error) {
	rt.archiveMu.Lock()
	defer rt.archiveMu.Unlock()
	id := t.rule.ID
	if v, ok := rt.archives[id]; ok {
		if v.activation == t.rule.EnabledAt && v.Live() {
			return v.Archive, nil
		}
		v.Close(false)
		delete(rt.archives, id)
	}
	if rt.writerCount(t.search != nil) >= maxArchives {
		return nil, logexport.ErrLimit
	}
	var a *logexport.Archive
	var err error
	var buffer logexport.DiskBuffer
	var binding string
	if t.search != nil {
		binding = t.search.Fingerprint()
		a, err = t.search.Start(rt.ctx, rt.binary)
	} else {
		binding = t.archive.Fingerprint()
		buffer, err = t.archive.Buffer(t.rule)
		if err == nil {
			a, err = t.archive.Start(rt.ctx, rt.binary, t.rule.Definition.DestinationID, strings.ToLower(t.rule.Definition.Format.Codec), buffer)
		}
	}
	if err != nil {
		return nil, err
	}
	rt.archives[id] = archiveWorker{search: t.search != nil, buffer: buffer, Archive: a, actor: t.rule.EnabledBy, activation: t.rule.EnabledAt, environment: t.endpoint.ID, binding: binding}
	return a, nil
}
func (h *Handler) closeArchive(rt *logRuntime, id string) {
	rt.archiveMu.Lock()
	defer rt.archiveMu.Unlock()
	if v, ok := rt.archives[id]; ok {
		v.Close(h.canFlushArchive(rt, v, id))
		delete(rt.archives, id)
	}
}
func (h *Handler) pruneArchives(rt *logRuntime, wanted map[string]exportTarget) {
	active := map[string]bool{}
	for _, t := range wanted {
		if t.archive != nil || t.search != nil {
			active[t.rule.ID] = true
		}
	}
	rt.archiveMu.Lock()
	defer rt.archiveMu.Unlock()
	for id, v := range rt.archives {
		if !active[id] {
			// A short-lived container can finish before the first batch timeout.
			// Flush it only while the approval and destination are still valid.
			v.Close(h.canFlushArchive(rt, v, id))
			delete(rt.archives, id)
		}
	}
}

func (h *Handler) canFlushArchive(rt *logRuntime, v archiveWorker, id string) bool {
	u, err := h.DataStore.User().Read(v.actor)
	if err != nil || u == nil || u.Role != portainer.AdministratorRole {
		return false
	}
	ep, err := h.DataStore.Endpoint().Endpoint(v.environment)
	if err != nil || ep.Type != portainer.DockerEnvironment || !strings.HasPrefix(ep.URL, "unix://") {
		return false
	}
	c, err := logexport.Read(h.DataStore, v.environment)
	if err != nil {
		return false
	}
	for _, r := range c.Rules {
		if r.ID == id && (r.EnabledAt == v.activation || r.EnabledBy == 0) {
			if v.search {
				target, ok := rt.search[v.environment]
				if !ok {
					return false
				}
				fp := target.Fingerprint()
				return c.SearchBindings[r.Definition.DestinationID] == fp && (v.binding == "" || v.binding == fp) && c.SearchRule(r)
			}
			target, ok := c.S3Target(rt.catalog, v.environment, r.Definition.DestinationID)
			return ok && (v.binding == "" || v.binding == target.Fingerprint())
		}
	}
	return false
}
