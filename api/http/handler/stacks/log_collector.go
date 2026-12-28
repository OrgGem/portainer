package stacks

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/go-units"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/docker/images"
	"github.com/portainer/portainer/api/docker/runtimeoptions"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/rs/zerolog/log"
)

const (
	collectorName = "portainer-vector"
	// timberio/vector:0.63.0-alpine, pinned by manifest digest
	collectorImage = "timberio/vector@sha256:de96ff111a4a060b655d75d0d2a3ced2e6d8c83399803b726e4800fc2a1dd343"
	// 0.62.0-alpine is retained for an explicit maintenance rollback only.
	previousImage     = "timberio/vector@sha256:149c77c09aabf16a3aa543abf9cea2e2152c1d9a7d4a45669fe7ad05f4ed8b27"
	workerLabel       = "io.portainer.log-export.storage-worker"
	collectorLabel    = "io.portainer.log-export.environment"
	collectorInterval = 15 * time.Second
)

func logAgent(ep *portainer.Endpoint) bool {
	return ep.Type == portainer.AgentOnDockerEnvironment || ep.Type == portainer.EdgeAgentOnDockerEnvironment
}

func logEnvironmentSupported(ep *portainer.Endpoint) bool {
	if ep == nil {
		return false
	}
	if ep.Type == portainer.EdgeAgentOnDockerEnvironment {
		return ep.EdgeID != "" && !ep.Edge.AsyncMode
	}
	return ep.Type == portainer.AgentOnDockerEnvironment || ep.Type == portainer.DockerEnvironment && strings.HasPrefix(ep.URL, "unix://")
}

// Do not open tunnels during inventory for unrelated Edge environments.
// Keep existing registrations reachable after removal from the pilot list.
func (h *Handler) logEnvironmentAvailable(ep *portainer.Endpoint) bool {
	if !logEnvironmentSupported(ep) {
		return false
	}
	if ep.Type != portainer.EdgeAgentOnDockerEnvironment || (listedEnvironment("PORTAINER_VECTOR_EDGE", ep.ID) && pilotCollector(ep.ID)) {
		return true
	}
	registered, err := logexport.HasCollector(h.DataStore, ep.ID)
	return err == nil && registered
}

type collectorRegistration = logexport.CollectorRegistration

type collectorStatus struct {
	ImageVersion    string       `json:",omitempty"`
	AvailableImages []string     `json:",omitempty"`
	Offline         bool         `json:",omitempty"`
	BlockingRules   []string     `json:",omitempty"`
	LocalPilot      bool         `json:",omitempty"`
	Preflight       *localReport `json:",omitempty"`
	collectorRegistration
	Running bool
	Missing bool
	Problem string
}

// @id LogCollector
// @summary Inspect the collector and current request
// @description Global administrator.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param requestId query string false "Operation ID from a tracked change. Returns 409 when superseded."
// @success 200 {object} collectorStatus "Success"
// @failure 400 "Invalid request"
// @failure 403 "Access denied"
// @failure 409 "Configuration changed or operation unavailable"
// @failure 500 "Server error"
// @router /stacks/log-mappings/collector [get]
func (h *Handler) logCollectorAPI(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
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
	if err != nil || !h.logEnvironmentAvailable(ep) || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Docker Standalone access required", nil)
	}
	if ep.Type == portainer.DockerEnvironment && !pilotCollector(ep.ID) {
		if registered, err := logexport.HasCollector(h.DataStore, ep.ID); err != nil || !registered {
			return httperror.Forbidden("Local collector pilot not enabled", nil)
		}
	}
	var options *runtimeoptions.Options
	var external *externalRequest
	action := "status"
	requestedImage := normalizeCollectorImage(q.Get("image"))
	if r.Method == http.MethodPost {
		action = q.Get("action")
		if !slices.Contains([]string{"install", "sync", "stop", "start", "remove", "preflight", "migrate", "accept", "revert", "return", "upgrade", "downgrade", "configure", "check-external", "connect", "disconnect"}, action) || q.Get("hostId") == "" {
			return httperror.BadRequest("Select a collector action and Docker host", nil)
		}
		trace.Enrich(r.Context(), func(e *audit.Event) {
			e.Action = "vector." + action
			e.EnvironmentID = id
		})
		if r.Body != nil {
			raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 65536))
			if readErr != nil {
				return httperror.BadRequest("Invalid collector container settings", nil)
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				r.Body = io.NopCloser(bytes.NewReader(raw))
				if action == "check-external" || action == "connect" {
					if decodeControlPayload(w, r, &external, 4096) != nil || external == nil || !external.valid(action) {
						return httperror.BadRequest("Provide a connection name and the checked configuration digest when connecting", nil)
					}
				} else if !slices.Contains([]string{"install", "preflight", "migrate", "configure"}, action) || decodeControlPayload(w, r, &options, 65536) != nil || options == nil {
					return httperror.BadRequest("Invalid collector container settings", nil)
				}
			}
		}
		if (action == "check-external" || action == "connect") && external == nil {
			return httperror.BadRequest("External Vector connection settings required", nil)
		}
		if action == "configure" && options == nil {
			return httperror.BadRequest("Container settings required", nil)
		}
		if requestedImage != "" {
			if !slices.Contains([]string{"install", "preflight", "migrate", "upgrade"}, action) {
				return httperror.BadRequest("Image override is only supported for install, preflight, migrate, or upgrade", nil)
			}
			if !validCollectorImage(requestedImage) {
				return httperror.BadRequest("Invalid collector image", nil)
			}
		}
	}
	ctx := r.Context()
	if action != "status" {
		ctx = context.WithoutCancel(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	status := h.manageCollectorAction(ctx, ep, action, q.Get("hostId"), q.Get("containerId"), requestedImage, options, external)
	status.Runtime = status.Runtime.Public()
	status.ElasticConnection = nil
	status.ElasticRetiredKey = ""
	status.ExternalStagedSHA = ""
	if status.ContainerID != "" {
		status.InstalledImage = resolveCollectorImage(status.InstalledImage)
		status.ImageVersion = imageVersion(status.InstalledImage)
	}
	if action == "status" {
		if token := q.Get("requestId"); token != "" && (status.Request == nil || token != status.Request.ID) {
			return httperror.Conflict("Routing request superseded or no longer available. Refresh the environment", nil)
		}
		if status.ContainerID != "" {
			c, err := logexport.Read(h.DataStore, ep.ID)
			if err != nil {
				return httperror.InternalServerError("Cannot read enabled rules", err)
			}
			status.BlockingRules = slices.Clone(status.StoppingRules)
			for _, rule := range c.Rules {
				if rule.EnabledBy != 0 && !slices.Contains(status.BlockingRules, rule.ID) {
					status.BlockingRules = append(status.BlockingRules, rule.ID)
				}
			}
			slices.Sort(status.BlockingRules)
		}
	}
	if action != "status" {
		log.Info().Int("environment", id).Int("actor", int(user.UserID)).Str("action", action).Bool("ok", status.Problem == "").Msg("Vector collector operation")
		if status.Problem != "" {
			return httperror.Conflict(status.Problem, nil)
		}
	}
	return response.JSON(w, status)
}

// Only explicitly registered Docker Standalone environments are reconciled.
// Each host keeps its last applied topology during a control-plane outage.
func (h *Handler) runCollectors(ctx context.Context) {
	// A synchronous Edge tunnel may take two check-in periods to open.
	// Keep that wait out of the Local and regular Agent scheduler.
	go h.runCollectorGroup(ctx, true)
	h.runCollectorGroup(ctx, false)
}
func (h *Handler) runCollectorGroup(ctx context.Context, edge bool) {
	timer := time.NewTicker(collectorInterval)
	defer timer.Stop()
	for {
		eps, err := h.DataStore.Endpoint().Endpoints()
		if err == nil {
			slots := make(chan struct{}, 4)
			var wg sync.WaitGroup
			for i := range eps {
				ep := &eps[i]
				if (ep.Type == portainer.EdgeAgentOnDockerEnvironment) != edge || !logEnvironmentSupported(ep) || ctx.Err() != nil {
					continue
				}
				reg, err := h.registration(ep.ID)
				if err != nil || reg.ContainerID == "" {
					continue
				}
				slots <- struct{}{}
				wg.Go(func() {
					defer func() { <-slots }()
					syncCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
					defer cancel()
					h.manageCollector(syncCtx, ep, "reconcile", "")
				})
			}
			wg.Wait()
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

type imageLister interface {
	ImageList(context.Context, image.ListOptions) ([]image.Summary, error)
}

func listVectorImages(ctx context.Context, d imageLister) []string {
	items, err := d.ImageList(ctx, image.ListOptions{})
	if err != nil {
		return nil
	}
	var out []string
	for _, item := range items {
		matchedTag := false
		for _, tag := range item.RepoTags {
			if tag == "" || tag == "<none>:<none>" {
				continue
			}
			if strings.Contains(strings.ToLower(tag), "vector") {
				out = append(out, tag)
				matchedTag = true
			}
		}
		if matchedTag {
			continue
		}
		for _, digest := range item.RepoDigests {
			if digest == "" || strings.HasPrefix(digest, "<none>@") {
				continue
			}
			if strings.Contains(strings.ToLower(digest), "vector") {
				out = append(out, digest)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

var errCollectorRuntime = errors.New("selected image does not provide /bin/sh and vector")

func ensureImage(ctx context.Context, d *client.Client, ref string) error {
	return images.EnsureManagedImage(ctx, d, nil, ref)
}
func ensureImageWithAuth(ctx context.Context, d *client.Client, ds dataservices.DataStore, ref string) error {
	return images.EnsureManagedImage(ctx, d, ds, ref)
}
func verifyCollectorRuntime(ctx context.Context, d *client.Client, img string) error {
	id, cleanup, err := newCollectorHelper(ctx, d, &container.Config{
		Image:      img,
		Entrypoint: []string{"/bin/sh", "-ec"},
		Cmd:        []string{"vector --version >/dev/null"},
	})
	if err != nil {
		return errCollectorRuntime
	}
	defer cleanup()
	if err := runCollectorHelper(ctx, d, id, nil); err != nil {
		return errCollectorRuntime
	}
	return nil
}

func (h *Handler) createCollectorImage(ctx context.Context, d *client.Client, env portainer.EndpointID, reg collectorRegistration) (string, error) {
	return createCollectorImageWithAuth(ctx, d, h.DataStore, env, reg)
}
func createCollectorImage(ctx context.Context, d *client.Client, env portainer.EndpointID, reg collectorRegistration) (string, error) {
	return createCollectorImageWithAuth(ctx, d, nil, env, reg)
}
func createCollectorImageWithAuth(ctx context.Context, d *client.Client, ds dataservices.DataStore, env portainer.EndpointID, reg collectorRegistration) (string, error) {
	volume, root, storage := reg.Volume, reg.LocalExportRoot, reg.Storage
	img := resolveCollectorImage(reg.InstalledImage)
	if !validCollectorImage(img) {
		return "", logexport.ErrInvalid
	}
	if err := ensureImageWithAuth(ctx, d, ds, img); err != nil {
		return "", err
	}
	if err := verifyCollectorRuntime(ctx, d, img); err != nil {
		return "", err
	}
	export := mount.Mount{Type: mount.TypeVolume, Source: volume, Target: "/exports"}
	if root != "" {
		export = mount.Mount{Type: mount.TypeBind, Source: root, Target: "/exports"}
	}
	config := &container.Config{
		Image:  img,
		Cmd:    []string{"--config", "/config/managed.json", "--threads", "1"},
		Labels: map[string]string{collectorLabel: strconv.Itoa(int(env)), "io.portainer.log-export.exclude": "true"},
		Env:    []string{"VECTOR_LOG=warn"},
	}
	if reg.ImageChange != nil {
		config.Labels[changeLabel] = reg.ImageChange.Token
	}
	if storage != nil && storage.HostWorker {
		config.Labels[workerLabel] = strconv.Itoa(int(env))
		export.ReadOnly = true
	}
	host := &container.HostConfig{
		ReadonlyRootfs: true,
		RestartPolicy:  container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		SecurityOpt:    []string{"no-new-privileges:true"}, CapDrop: []string{"ALL"},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "5m", "max-file": "2"}},
		Mounts: []mount.Mount{
			{Type: mount.TypeBind, Source: "/var/run/docker.sock", Target: "/var/run/docker.sock", ReadOnly: true},
			export,
			{Type: mount.TypeVolume, Source: volume + "-config", Target: "/config", ReadOnly: true},
			{Type: mount.TypeVolume, Source: volume + "-data", Target: "/var/lib/vector"},
		},
	}
	reg.Runtime.Apply(config, host)
	created, err := d.ContainerCreate(ctx, config, host, nil, nil, collectorName)
	return created.ID, err
}

type sourceInspector interface {
	ContainerInspect(context.Context, string) (container.InspectResponse, error)
}

// Confirm a disappearing replica. Do not interpret a transient inspection
// failure as a successful revocation of just part of the route list.
func inspectSource(ctx context.Context, d sourceInspector, id string) (container.InspectResponse, error) {
	v, err := d.ContainerInspect(ctx, id)
	if errdefs.IsNotFound(err) {
		return d.ContainerInspect(ctx, id)
	}
	return v, err
}

// Inspect the same effective logging configuration Docker uses. An unset
// or unlimited segment is not evidence of a particular retention window.
func jsonFileSegment(cfg container.LogConfig) int64 {
	if cfg.Type == "json-file" {
		if n, err := units.RAMInBytes(cfg.Config["max-size"]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func (h *Handler) collectorRoutes(ctx context.Context, d *client.Client, ep *portainer.Endpoint, c logexport.Config) ([]logexport.CollectorRoute, error) {
	reg, err := h.registration(ep.ID)
	if err != nil {
		return nil, err
	}
	targets, err := h.exportTargetsWithClient(ctx, d, ep, c, "", reg)
	if err != nil {
		return nil, err
	}
	var routes []logexport.CollectorRoute
	for _, t := range targets {
		v, err := inspectSource(ctx, d, t.replica.ID)
		if err != nil {
			if errdefs.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		if !t.verify(v) || v.Config.Tty && t.rule.Definition.Stream != "both" || t.search != nil && !t.search.AgentCompatible() {
			continue
		}
		m := t.eventMetadata(v)
		var stackID portainer.StackID
		if t.stack != nil {
			stackID = t.stack.ID
		}
		routes = append(routes, logexport.CollectorRoute{JSONFileSegmentBytes: jsonFileSegment(v.HostConfig.LogConfig), Storage: reg.Storage, Rule: t.rule, Meta: m, EnvironmentID: ep.ID, StackID: stackID, Directory: t.directory(), Elastic: t.elastic, Loki: t.search, S3: t.archive})
	}
	slices.SortFunc(routes, func(a, b logexport.CollectorRoute) int { return cmp.Compare(routeKey(a), routeKey(b)) })
	return routes, nil
}

func (h *Handler) collectorLock(id portainer.EndpointID) *collectorLock {
	val, _ := h.collectors.LoadOrStore(id, &collectorLock{})
	return val.(*collectorLock)
}

type collectorLock struct {
	sync.Mutex
	sample  sync.Mutex
	problem string
}

func (h *Handler) manageCollector(ctx context.Context, ep *portainer.Endpoint, action, hostID string) (status collectorStatus) {
	return h.manageCollectorForID(ctx, ep, action, hostID, "")
}
func (h *Handler) manageCollectorForID(ctx context.Context, ep *portainer.Endpoint, action, hostID, expectedID string) (status collectorStatus) {
	return h.manageCollectorWithImage(ctx, ep, action, hostID, expectedID, "", nil)
}
func (h *Handler) manageCollectorWithImage(ctx context.Context, ep *portainer.Endpoint, action, hostID, expectedID, requestedImage string, options *runtimeoptions.Options) (status collectorStatus) {
	return h.manageCollectorAction(ctx, ep, action, hostID, expectedID, requestedImage, options, nil)
}

func (h *Handler) manageCollectorAction(ctx context.Context, ep *portainer.Endpoint, action, hostID, expectedID, requestedImage string, options *runtimeoptions.Options, external *externalRequest) (status collectorStatus) {
	lock := h.collectorLock(ep.ID)
	lock.Lock()
	defer lock.Unlock()
	verifiedPausedDrift := false
	defer func() {
		if action == "status" {
			if status.Problem == "" {
				status.Problem = lock.problem
			}
		} else if action == "reconcile" || status.Problem == "" {
			lock.problem = status.Problem
		}
		if status.Problem != "" && (status.SyncState == "Synced" || (status.SyncState == "Paused" && !verifiedPausedDrift)) {
			status.SyncState = "Unverified"
		}
	}()
	fail := func(problem string) collectorStatus {
		status.Problem = problem
		return status
	}
	reg, err := h.registration(ep.ID)
	if err != nil {
		return fail("Cannot load collector registration")
	}
	status.collectorRegistration = reg
	if reg.External != nil {
		if !externalActionAllowed(action, reg.ContainerID, expectedID) {
			return fail("Confirm the exact external Vector container. Its lifecycle is managed outside Portainer")
		}
	} else if action == "disconnect" {
		return fail("No external Vector connection")
	} else if expectedID != "" && (action == "sync" || action == "start" || action == "stop") && expectedID != reg.ContainerID {
		return fail("Collector changed. Refresh before applying this action")
	}
	if len(reg.DailyWorkers) > 0 && (action == "remove" || action == "return" || action == "revert") {
		return fail("Disable scheduled daily files before removing or handing back the collector")
	}
	db := h.DataStore.Connection()
	key := collectorKey(ep.ID)
	save := func() error { return db.UpdateObject(logexport.Bucket, key, &status.collectorRegistration) }
	// Persist the requested pause even when the host is temporarily offline.
	// A Docker inspection is still required before reporting Paused.
	if action == "stop" && reg.ImageChange == nil {
		if reg.ContainerID == "" || hostID == "" || reg.HostID != hostID {
			return fail("Confirm the registered Docker host before stopping Vector")
		}
		status.Paused = true
		status.ReturnAt = 0
		status.SyncState = "Pausing"
		if reg.External != nil {
			status.DesiredRevision++
			status.SyncState = "Pending"
			status.PendingStop = true
		}
		if save() != nil {
			return fail("Cannot save requested pause")
		}
	}
	if h.DockerClientFactory == nil {
		status.Offline = true
		return fail("Cannot load collector registration")
	}
	timeout := 90 * time.Second
	d, err := h.DockerClientFactory.CreateClient(ep, "", &timeout)
	if err != nil {
		status.Offline = true
		return fail("Cannot connect to Docker")
	}
	defer func() { _ = d.Close() }()
	info, err := d.Info(ctx)
	if err != nil || info.ID == "" {
		status.Offline = true
		return fail("Cannot verify Docker host")
	}
	if info.OSType != "linux" || info.Swarm.LocalNodeState != "inactive" {
		return fail("Requires a Linux Docker Standalone host")
	}
	if reg.HostID != "" && reg.HostID != info.ID || hostID != "" && hostID != info.ID {
		return fail("Docker host changed. Check the original Agent registration")
	}
	status.HostID = info.ID
	hostLock, _ := h.collectors.LoadOrStore(info.ID, &sync.Mutex{})
	mu := hostLock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if action == "connect" || action == "check-external" {
		return h.connectExternal(ctx, d, ep, status, action, expectedID, external)
	}
	if reg.External != nil {
		return h.manageExternal(ctx, d, ep, status, action)
	}
	// Quarantine belongs only to the registered Vector container. Do not
	// alter the registration, restart the collector or stop its Agent.
	target := runtimepolicy.Quarantine{ID: reg.ContainerID, Name: collectorName}
	if action != "status" && action != "stop" && action != "remove" {
		if err := runtimepolicy.CheckQuarantine(info.ID, target); err != nil {
			return fail(err.Error())
		}
	}
	if reg.ImageChange != nil {
		if action != "reconcile" {
			return fail("Image maintenance is pending. Wait for host reconciliation")
		}
		if err := h.finishImageChange(ctx, d, ep.ID, reg); err != nil {
			return fail("Cannot recover image maintenance. Verify collector names and ownership")
		}
		status.ImageChange = nil
		return status
	}
	v, err := d.ContainerInspect(ctx, collectorName)
	missing := errdefs.IsNotFound(err)
	if err != nil && !missing {
		status.Offline = true
		return fail("Cannot inspect Vector container")
	}
	if !missing {
		if action == "status" && reg.ContainerID == "" && v.Config != nil && v.Config.Labels[collectorLabel] == "" {
			// A user-provided Vector may itself be named portainer-vector.
			status.AvailableImages = listVectorImages(ctx, d)
			return status
		}
		if !ownsCollector(v, reg, ep.ID) {
			return fail("Name portainer-vector is already in use by another container or environment")
		}
		status.Running = v.State.Running && !v.State.Restarting && !v.State.Paused
		if status.SyncState == "Synced" && (!status.Running || v.State.StartedAt != reg.StartedAt) {
			status.SyncState = "Verifying"
		}
	}
	if missing && (reg.ContainerID != "" || action == "install" || action == "migrate" || action == "preflight") {
		// A renamed collector still has a socket and may still be exporting.
		// Check the management label before creating any replacement.
		existing, err := d.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", collectorLabel))})
		if err != nil || len(existing) > 0 {
			return fail("Check for an existing or renamed Vector collector on this Docker host")
		}
	}
	runtimeDrift := !missing && !reg.Runtime.Matches(v)
	if runtimeDrift && action != "stop" && action != "remove" && action != "configure" && action != "status" {
		return fail("Vector container settings changed. Check the container mounts, environment and network")
	}
	if slices.Contains([]string{"install", "preflight", "migrate", "configure", "upgrade", "downgrade", "start"}, action) {
		options, err = runtimeoptions.Resolve(ctx, d, options, reg.Runtime)
		if err != nil {
			return fail(err.Error())
		}
	}
	if action == "upgrade" || action == "downgrade" || action == "configure" {
		if missing || expectedID == "" || expectedID != reg.ContainerID || v.State.Running || v.State.Restarting || v.State.Paused {
			return fail("Confirm the exact stopped collector before changing its image or settings")
		}
		return h.replaceCollectorImage(ctx, d, ep.ID, status, action, requestedImage, options)
	}
	status.LocalPilot = ep.Type == portainer.DockerEnvironment && reg.ContainerID == "" && pilotCollector(ep.ID) && (os.Getenv("PORTAINER_LOG_EXPORT_ROOT") != "" || os.Getenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT") != "")
	if action == "preflight" || action == "migrate" {
		if !status.LocalPilot || !missing {
			return fail("Select an eligible Local environment")
		}
		if action == "preflight" {
			status.Preflight = h.migrationReport(ctx, d, ep, requestedImage)
			return status
		}
		status.Runtime = options
		status = h.beginLocal(ctx, d, ep, status, requestedImage)
		if status.Problem != "" {
			return status
		}
		v, err = d.ContainerInspect(ctx, status.ContainerID)
		if err != nil || !ownsCollector(v, status.collectorRegistration, ep.ID) {
			return fail("Cannot verify the prepared collector")
		}
		return h.finishReplay(ctx, d, ep, h.applyCollector(ctx, ep, d, status, action, v))
	}
	if action == "return" {
		if missing || reg.LocalExportRoot == "" || ep.Type != portainer.DockerEnvironment {
			return fail("Verify the registered Local collector first")
		}
		return h.returnLocal(ctx, d, ep, status, v)
	}
	if action == "revert" {
		if missing || reg.LocalExportRoot == "" {
			return fail("Verify the registered Local collector first")
		}
		return h.revertLocal(ctx, d, ep, status)
	}
	if action == "accept" {
		if !h.canAcceptLocal(ctx, d, ep, status) {
			return fail("Verify the Local configuration and output before finishing the transfer")
		}
		status.Migration = localManaged
		if err := save(); err != nil {
			return fail("Cannot save the operator confirmation")
		}
		return status
	}
	if action == "status" {
		status.AvailableImages = listVectorImages(ctx, d)
		if reg.ContainerID == "" && !status.LocalPilot {
			status.Storage, err = logexport.StorageForInstall(os.Getenv("PORTAINER_VECTOR_STORAGE"), ep.ID, info.ID)
			if err != nil {
				return fail("Check PORTAINER_VECTOR_STORAGE and its environment and Docker host IDs")
			}
		}
		if status.ReturnAt != 0 {
			status.Problem = "Planned return interrupted. Check Host output and retained Docker logs before resuming"
		}
		if status.Paused && status.Running {
			status.SyncState = "Pausing"
		}
		if status.LastError != "" {
			status.Problem = status.LastError
		}
		if err := runtimepolicy.CheckQuarantine(info.ID, target); err != nil {
			status.Problem = err.Error()
		}
		if runtimeDrift {
			status.Problem = "Vector container settings changed. Check the container mounts, environment and network"
			if status.Paused && !status.Running && status.SyncState == "Paused" {
				verifiedPausedDrift = true
			}
		}
		if missing && reg.ContainerID != "" {
			status.Missing = true
			return fail("Registered container missing. Reinstall on this host")
		}
		return status
	}
	if missing {
		if action != "install" {
			if reg.ContainerID == "" {
				return fail("Install Vector first")
			}
			return fail("Registered container missing. Reinstall on this host")
		}
		if ep.Type == portainer.DockerEnvironment && reg.ContainerID == "" && (!pilotCollector(ep.ID) || os.Getenv("PORTAINER_LOG_EXPORT_ROOT") != "" || os.Getenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT") != "") {
			return fail("Local pilot requires a new host without legacy log storage")
		}
		targetImg := resolveCollectorImage(cmp.Or(requestedImage, status.InstalledImage))
		if status.LocalExportRoot != "" {
			if !h.localReady(reg) {
				return fail("Cannot verify the Local export mount")
			}
			if err := ensureImageWithAuth(ctx, d, h.DataStore, targetImg); err != nil {
				return fail("Cannot install Vector. Check the image, Docker socket, host paths, volumes and network")
			}
			if err := verifyCollectorRuntime(ctx, d, targetImg); err != nil {
				return fail("Selected image must include /bin/sh and the vector binary (for example, an alpine Vector image)")
			}
			if checkLocalMount(ctx, d, h.exports.host, reg.LocalExportRoot, targetImg) != nil {
				return fail("Cannot verify the Local export mount")
			}
		}
		if reg.ContainerID == "" && logAgent(ep) && h.hasLocalWriter(ctx, info.ID) {
			return fail("Verify and stop the existing Local exports before installing Vector through an Agent")
		}
		if reg.ContainerID == "" {
			if ep.Type == portainer.EdgeAgentOnDockerEnvironment && (!h.logEnvironmentAvailable(ep) || !pilotCollector(ep.ID)) {
				return fail("Enable Edge and hot reload for this environment before installing Vector")
			}
			status.Storage, err = logexport.StorageForInstall(os.Getenv("PORTAINER_VECTOR_STORAGE"), ep.ID, info.ID)
			if err != nil {
				return fail("Check PORTAINER_VECTOR_STORAGE and its environment and Docker host IDs")
			}
		}
		if status.Volume == "" {
			status.Volume = "portainer-vector-" + uuid.NewString()
		}
		if requestedImage != "" {
			status.InstalledImage = requestedImage
		} else if status.InstalledImage == "" {
			status.InstalledImage = collectorImage
		}
		status.Runtime = options
		id, err := h.createCollectorImage(ctx, d, ep.ID, status.collectorRegistration)
		if err != nil {
			if errors.Is(err, errCollectorRuntime) {
				return fail("Selected image must include /bin/sh and the vector binary (for example, an alpine Vector image)")
			}
			return fail("Cannot install Vector. Check the image, Docker socket, host paths, volumes and network")
		}
		status.ContainerID = id
		status.HotReload = reg.HotReload || pilotCollector(ep.ID)
		status.Digest = ""
		status.Readers = nil
		status.Applied = 0
		status.Paused = reg.Paused
		if status.Paused {
			status.SyncState = "Paused"
		}
		if err := h.registerCollector(ep, status.collectorRegistration); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = d.ContainerRemove(cleanup, id, container.RemoveOptions{Force: true})
			cancel()
			return fail("Cannot register collector. Check environment ownership and existing readers")
		}
	}
	// A leftover return boundary means the prior request did not finish.
	// Resume normal routing on the next apply, without replaying an
	// ambiguous interval. A confirmed pause is handled separately.
	if status.ReturnAt != 0 && (!status.Paused || action == "start") {
		status.ReturnAt = 0
		status.ReplayState = replayUncertain
		status.SyncState = "Pending"
		status.DesiredRevision++
		if save() != nil {
			return fail("Cannot clear the interrupted return")
		}
	}
	if action == "start" && status.Paused {
		status.Paused = false
		status.SyncState = "Pending"
		status.DesiredRevision++
		if save() != nil {
			return fail("Cannot save requested start")
		}
	}
	if action == "remove" {
		if reg.LocalExportRoot != "" {
			return fail("Return the migrated Local collector to the built-in writer instead of removing it")
		}
		if !reg.Paused || reg.PendingStop || len(reg.StoppingRules) > 0 || reg.SyncState != "Paused" {
			return fail("Confirm that Vector and all pending routes have stopped before removing it")
		}
		c, err := logexport.Read(h.DataStore, ep.ID)
		if err != nil || slices.ContainsFunc(c.Rules, func(rule logexport.Rule) bool { return rule.EnabledBy != 0 }) {
			return fail("Stop enabled export rules before removing their collector")
		}
		if reg.ElasticRetiredKey != "" || reg.ElasticConnection != nil && reg.ElasticConnection.KeyID != "" {
			if missing || v.Image == "" {
				return fail("Verify the Vector container before clearing the Elasticsearch key")
			}
			helper := reg
			helper.InstalledImage = v.Image
			if reg.ElasticRetiredKey != "" && writeElasticKey(ctx, d, helper, reg.ElasticRetiredKey, "") != nil || reg.ElasticConnection != nil && reg.ElasticConnection.KeyID != "" && writeElasticKey(ctx, d, helper, reg.ElasticConnection.KeyID, "") != nil {
				return fail("Cannot clear Elasticsearch credentials from the collector")
			}
		}
		if stopCollector(ctx, d, status.ContainerID) != nil || d.ContainerRemove(ctx, status.ContainerID, container.RemoveOptions{}) != nil || h.unregisterCollector(ep.ID, reg) != nil {
			return fail("Could not remove registered collector")
		}
		return collectorStatus{AvailableImages: listVectorImages(ctx, d), collectorRegistration: collectorRegistration{HostID: info.ID}}
	}
	if status.Paused {
		if !missing && (v.State.Running || v.State.Restarting) && (&dockerApply{d: d, ep: ep.ID, reg: status.collectorRegistration}).halt(ctx) != nil {
			return fail("Cannot stop Vector")
		}
		status.Running = false
		if status.PendingStop || status.SyncState != "Paused" || status.LastError != "" {
			status.PendingStop = false
			status.StoppingRules = nil
			status.SyncState = "Paused"
			status.LastError = ""
			if save() != nil {
				return fail("Cannot record collector pause")
			}
		}
		return status
	}
	if status.Migration == localDraining {
		if h.exports == nil {
			return fail("Restore the Local writer configuration to continue")
		}
		h.exports.supervisor.Lock()
		status = h.completeDrain(ctx, ep, status)
		h.exports.supervisor.Unlock()
		if status.Problem != "" {
			return status
		}
	}
	if action == "sync" && pilotCollector(ep.ID) {
		status.HotReload = true
	}
	return h.finishReplay(ctx, d, ep, h.applyCollector(ctx, ep, d, status, action, v))
}

func stopCollector(ctx context.Context, d *client.Client, id string) error {
	secs := 8
	return d.ContainerStop(ctx, id, container.StopOptions{Timeout: &secs})
}
