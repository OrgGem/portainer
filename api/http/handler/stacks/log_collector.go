package stacks

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/rs/zerolog/log"
)

const (
	collectorName = "portainer-vector"
	// timberio/vector:0.63.0-alpine, pinned by manifest digest
	collectorImage    = "timberio/vector@sha256:de96ff111a4a060b655d75d0d2a3ced2e6d8c83399803b726e4800fc2a1dd343"
	collectorLabel    = "io.portainer.log-export.environment"
	collectorInterval = 15 * time.Second
)

func logEnvironmentSupported(ep *portainer.Endpoint) bool {
	return ep != nil && (ep.Type == portainer.AgentOnDockerEnvironment || ep.Type == portainer.DockerEnvironment && strings.HasPrefix(ep.URL, "unix://"))
}

type collectorRegistration struct {
	HostID, ContainerID, Volume, Digest string
	Paused                              bool
	Applied                             int64
	Readers                             map[string]int
}

type collectorStatus struct {
	collectorRegistration
	Running bool
	Missing bool
	Problem string
}

func collectorKey(id portainer.EndpointID) []byte {
	return []byte(fmt.Sprintf("collector/%d", id))
}
func (h *Handler) registration(id portainer.EndpointID) (collectorRegistration, error) {
	var reg collectorRegistration
	err := h.DataStore.Connection().GetObject(logexport.Bucket, collectorKey(id), &reg)
	if dataservices.IsErrObjectNotFound(err) {
		return collectorRegistration{}, nil
	}
	return reg, err
}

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
	if err != nil || ep.Type != portainer.AgentOnDockerEnvironment || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Docker Agent access required", nil)
	}
	action := "status"
	if r.Method == http.MethodPost {
		action = q.Get("action")
		if !slices.Contains([]string{"install", "sync", "stop", "start", "remove"}, action) || q.Get("hostId") == "" {
			return httperror.BadRequest("Select a collector action and Docker host", nil)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	status := h.manageCollector(ctx, ep, action, q.Get("hostId"))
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
	timer := time.NewTicker(collectorInterval)
	defer timer.Stop()
	for {
		eps, err := h.DataStore.Endpoint().Endpoints()
		if err == nil {
			slots := make(chan struct{}, 4)
			var wg sync.WaitGroup
			for i := range eps {
				ep := &eps[i]
				if ep.Type != portainer.AgentOnDockerEnvironment || ctx.Err() != nil {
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

func ownsCollector(v container.InspectResponse, reg collectorRegistration, id portainer.EndpointID) bool {
	return v.ContainerJSONBase != nil && v.ID != "" && v.ID == reg.ContainerID && v.Config != nil && v.State != nil &&
		v.Name == "/"+collectorName && v.Config.Image == collectorImage && v.Config.Labels[collectorLabel] == strconv.Itoa(int(id))
}

func createCollector(ctx context.Context, d *client.Client, env portainer.EndpointID, volume string) (string, error) {
	if _, err := d.ImageInspect(ctx, collectorImage); err != nil {
		rd, err := d.ImagePull(ctx, collectorImage, image.PullOptions{})
		if err != nil {
			return "", err
		}
		_, err = io.Copy(io.Discard, rd)
		_ = rd.Close()
		if err != nil {
			return "", err
		}
		if _, err = d.ImageInspect(ctx, collectorImage); err != nil {
			return "", err
		}
	}
	config := &container.Config{
		Image:  collectorImage,
		Cmd:    []string{"--config", "/config/managed.json", "--threads", "1"},
		Labels: map[string]string{collectorLabel: strconv.Itoa(int(env)), "io.portainer.log-export.exclude": "true"},
		Env:    []string{"VECTOR_LOG=warn"},
	}
	host := &container.HostConfig{
		ReadonlyRootfs: true,
		RestartPolicy:  container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		SecurityOpt:    []string{"no-new-privileges:true"}, CapDrop: []string{"ALL"},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "5m", "max-file": "2"}},
		Mounts: []mount.Mount{
			{Type: mount.TypeBind, Source: "/var/run/docker.sock", Target: "/var/run/docker.sock", ReadOnly: true},
			{Type: mount.TypeVolume, Source: volume, Target: "/exports"},
			{Type: mount.TypeVolume, Source: volume + "-config", Target: "/config", ReadOnly: true},
			{Type: mount.TypeVolume, Source: volume + "-data", Target: "/var/lib/vector"},
		},
	}
	created, err := d.ContainerCreate(ctx, config, host, nil, nil, collectorName)
	return created.ID, err
}

// Stage and validate without the Docker socket or access to exported logs.
// The long-lived collector can only read this volume. This also works with
// rootless Docker engines which cannot remount a stopped container's socket.
func writeCollectorConfig(ctx context.Context, d *client.Client, volume string, config []byte) error {
	validator, err := d.ContainerCreate(ctx, &container.Config{
		Image: collectorImage, Cmd: []string{"validate", "--no-environment", "/config/managed.json"},
		Labels: map[string]string{"io.portainer.log-export.exclude": "true"},
	}, &container.HostConfig{
		NetworkMode: "none", CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"},
		Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: volume + "-config", Target: "/config"}},
	}, nil, nil, "")
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := d.ContainerRemove(cleanup, validator.ID, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
			log.Warn().Str("validator", validator.ID).Msg("Failed to remove temporary Vector validator")
		}
	}()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "managed.json", Mode: 0600, Size: int64(len(config))}); err != nil {
		return err
	}
	if _, err := tw.Write(config); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err = d.CopyToContainer(ctx, validator.ID, "/config", &buf, container.CopyToContainerOptions{}); err != nil {
		return err
	}
	if err = d.ContainerStart(ctx, validator.ID, container.StartOptions{}); err != nil {
		return err
	}
	done, failed := d.ContainerWait(ctx, validator.ID, container.WaitConditionNotRunning)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-failed:
		if err == nil {
			return logexport.ErrInvalid
		}
		return err
	case result, ok := <-done:
		if !ok || result.StatusCode != 0 || result.Error != nil {
			return logexport.ErrInvalid
		}
		return nil
	}
}

func (h *Handler) collectorRoutes(ctx context.Context, d *client.Client, ep *portainer.Endpoint, c logexport.Config) ([]logexport.CollectorRoute, error) {
	targets, err := h.exportTargets(ctx, ep, c, "")
	if err != nil {
		return nil, err
	}
	if len(targets) > 32 {
		return nil, logexport.ErrLimit
	}
	var routes []logexport.CollectorRoute
	for _, t := range targets {
		v, err := d.ContainerInspect(ctx, t.replica.ID)
		if err != nil || !t.verify(v) || v.Config.Tty && t.rule.Definition.Stream != "both" || t.search != nil && !t.search.AgentCompatible() {
			continue
		}
		m := logexport.Event{ContainerName: t.replica.Name, ContainerID: t.replica.ID, Service: t.replica.Service, Environment: ep.Name}
		var stackID portainer.StackID
		if t.stack != nil {
			m.Stack = t.stack.Name
			stackID = t.stack.ID
			if t.stack.CurrentDeploymentInfo != nil && v.Config.Labels["org.opencontainers.image.revision"] == t.stack.CurrentDeploymentInfo.ConfigHash {
				m.Commit = t.stack.CurrentDeploymentInfo.ConfigHash
			}
		}
		routes = append(routes, logexport.CollectorRoute{Rule: t.rule, Meta: m, EnvironmentID: ep.ID, StackID: stackID, Directory: t.directory(), Loki: t.search, S3: t.archive})
	}
	return routes, nil
}

type collectorLock struct {
	sync.Mutex
	problem string
}

func (h *Handler) manageCollector(ctx context.Context, ep *portainer.Endpoint, action, hostID string) (status collectorStatus) {
	val, _ := h.collectors.LoadOrStore(ep.ID, &collectorLock{})
	lock := val.(*collectorLock)
	lock.Lock()
	defer lock.Unlock()
	defer func() {
		if action == "status" {
			if status.Problem == "" {
				status.Problem = lock.problem
			}
		} else if action == "reconcile" || status.Problem == "" {
			lock.problem = status.Problem
		}
	}()
	fail := func(problem string) collectorStatus {
		status.Problem = problem
		return status
	}
	reg, err := h.registration(ep.ID)
	if err != nil || h.DockerClientFactory == nil {
		return fail("Cannot load collector registration")
	}
	status.collectorRegistration = reg
	timeout := 90 * time.Second
	d, err := h.DockerClientFactory.CreateClient(ep, "", &timeout)
	if err != nil {
		return fail("Cannot connect to Agent")
	}
	defer func() { _ = d.Close() }()
	info, err := d.Info(ctx)
	if err != nil || info.ID == "" {
		return fail("Cannot verify Docker host through Agent")
	}
	if info.OSType != "linux" || info.Swarm.LocalNodeState != "inactive" {
		return fail("Requires a Linux Docker Standalone host")
	}
	if reg.HostID != "" && reg.HostID != info.ID || hostID != "" && hostID != info.ID {
		return fail("Docker host changed. Check the original Agent registration")
	}
	status.HostID = info.ID
	v, err := d.ContainerInspect(ctx, collectorName)
	missing := errdefs.IsNotFound(err)
	if err != nil && !missing {
		return fail("Cannot inspect Vector container")
	}
	if !missing {
		if !ownsCollector(v, reg, ep.ID) {
			return fail("Name portainer-vector is already in use by another container or environment")
		}
		status.Running = v.State.Running && !v.State.Restarting && !v.State.Paused
	}
	if missing && (reg.ContainerID != "" || action == "install") {
		// A renamed collector still has a socket and may still be exporting.
		// Check the management label before creating any replacement.
		existing, err := d.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", collectorLabel))})
		if err != nil || len(existing) > 0 {
			return fail("Check for an existing or renamed Vector collector on this Docker host")
		}
	}
	if action == "status" {
		if missing && reg.ContainerID != "" {
			status.Missing = true
			return fail("Registered container missing. Reinstall on this host")
		}
		return status
	}
	db := h.DataStore.Connection()
	key := collectorKey(ep.ID)
	save := func() error { return db.UpdateObject(logexport.Bucket, key, &status.collectorRegistration) }
	if missing {
		if action != "install" {
			if reg.ContainerID == "" {
				return fail("Install Vector first")
			}
			return fail("Registered container missing. Reinstall on this host")
		}
		if status.Volume == "" {
			status.Volume = "portainer-vector-" + uuid.NewString()
		}
		id, err := createCollector(ctx, d, ep.ID, status.Volume)
		if err != nil {
			return fail("Cannot install Vector. Check the image, Docker socket and name")
		}
		status.ContainerID = id
		status.Digest = ""
		status.Readers = nil
		status.Applied = 0
		status.Paused = false
		if save() != nil {
			_ = d.ContainerRemove(ctx, id, container.RemoveOptions{})
			return fail("Cannot register collector")
		}
	}
	if action == "stop" {
		status.Paused = true
		if save() != nil {
			return fail("Cannot save stopped state")
		}
	}
	if action == "start" {
		status.Paused = false
	}
	if action == "remove" {
		if !reg.Paused {
			return fail("Stop Vector before removing it")
		}
		c, err := logexport.Read(h.DataStore, ep.ID)
		if err != nil || slices.ContainsFunc(c.Rules, func(rule logexport.Rule) bool { return rule.EnabledBy != 0 }) {
			return fail("Stop enabled export rules before removing their collector")
		}
		if stopCollector(ctx, d, status.ContainerID) != nil || d.ContainerRemove(ctx, status.ContainerID, container.RemoveOptions{}) != nil || db.DeleteObject(logexport.Bucket, key) != nil {
			return fail("Could not remove registered collector")
		}
		return collectorStatus{collectorRegistration: collectorRegistration{HostID: info.ID}}
	}
	if status.Paused {
		if !missing && (v.State.Running || v.State.Restarting) && stopCollector(ctx, d, status.ContainerID) != nil {
			return fail("Cannot stop Vector")
		}
		status.Running = false
		return status
	}
	return h.applyCollector(ctx, ep, d, status, action, missing)
}

func stopCollector(ctx context.Context, d *client.Client, id string) error {
	secs := 8
	return d.ContainerStop(ctx, id, container.StopOptions{Timeout: &secs})
}

func (h *Handler) applyCollector(ctx context.Context, ep *portainer.Endpoint, d *client.Client, status collectorStatus, action string, missing bool) collectorStatus {
	fail := func(problem string) collectorStatus { status.Problem = problem; return status }
	stop := func() error {
		if missing {
			return nil
		}
		err := stopCollector(ctx, d, status.ContainerID)
		if err == nil {
			status.Running = false
		}
		return err
	}
	c, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil {
		return fail("Cannot read approved rules")
	}
	routes, err := h.collectorRoutes(ctx, d, ep, c)
	if err != nil && !errors.Is(err, logexport.ErrLimit) {
		return fail("Cannot verify Docker sources")
	}
	config, buildErr := logexport.CollectorConfig(routes)
	if err != nil || buildErr != nil {
		if stop() != nil {
			return fail("Cannot stop Vector after invalid configuration")
		}
		return fail("Invalid configuration or more than 32 replica routes. Vector stopped")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(config))
	if status.Digest == digest && status.Running && action != "sync" && action != "start" {
		return status
	}
	// Stop the old topology before replacing the file. A revoked route must
	// never keep exporting because a new config could not be installed.
	if !missing && stop() != nil {
		return fail("Cannot stop previous Vector configuration")
	}
	if writeCollectorConfig(ctx, d, status.Volume, config) != nil {
		return fail("Cannot stage or validate Vector configuration through Agent")
	}
	if d.ContainerStart(ctx, status.ContainerID, container.StartOptions{}) != nil {
		return fail("Cannot start Vector")
	}
	select {
	case <-ctx.Done():
		return fail("Agent timed out while starting Vector")
	case <-time.After(800 * time.Millisecond):
	}
	running, err := d.ContainerInspect(ctx, status.ContainerID)
	if err != nil || !ownsCollector(running, status.collectorRegistration, ep.ID) || !running.State.Running || running.State.Restarting {
		_ = stop()
		return fail("Vector failed to start. Check collector logs on the host")
	}
	status.Running = true
	status.Digest = digest
	status.Applied = time.Now().Unix()
	status.Readers = map[string]int{}
	for _, route := range routes {
		status.Readers[route.Rule.ID]++
	}
	if h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &status.collectorRegistration) != nil {
		return fail("Unable to record applied configuration")
	}
	return status
}
