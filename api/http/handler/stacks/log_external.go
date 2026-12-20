package stacks

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/stacks/logexport"
)

// The operator reserves one file. Never import or overwrite arbitrary Vector
// pipelines. Extra non-Portainer pipelines are loaded as separate config files.
const externalBootstrap = `{"data_dir":"/var/lib/vector","timezone":"UTC","sources":{"init":{"type":"internal_metrics"}},"sinks":{"idle":{"type":"blackhole","inputs":["init"]}}}`

var externalDigest = regexp.MustCompile("^[0-9a-f]{64}$")
var idleTag = regexp.MustCompile(`^\. = \{"message": "([0-9]+) ([a-f0-9-]{36}) `)

type externalRequest struct {
	Name    string
	FileSHA string
}

func (r *externalRequest) valid(action string) bool {
	r.Name = strings.TrimSpace(r.Name)
	return r.Name != "" && utf8.ValidString(r.Name) && utf8.RuneCountInString(r.Name) <= 64 && strings.IndexFunc(r.Name, unicode.IsControl) < 0 &&
		(action == "check-external" && r.FileSHA == "" || action == "connect" && externalDigest.MatchString(r.FileSHA))
}

// A clean disconnect leaves the already acknowledged idle topology running.
// Regenerate the whole document to recognize it. A marker alone is not proof.
func externalIdleFile(body []byte) bool {
	var graph, bootstrap map[string]any
	if json.Unmarshal(body, &graph) != nil {
		return false
	}
	if json.Unmarshal([]byte(externalBootstrap), &bootstrap) == nil && reflect.DeepEqual(graph, bootstrap) {
		return true
	}
	transforms, _ := graph["transforms"].(map[string]any)
	ack, _ := transforms["acktag"].(map[string]any)
	program, _ := ack["source"].(string)
	match := idleTag.FindStringSubmatch(program)
	if len(match) != 3 {
		return false
	}
	revision, err := strconv.ParseUint(match[1], 10, 64)
	if err != nil {
		return false
	}
	idle, err := logexport.CollectorConfig(nil)
	if err != nil {
		return false
	}
	canonical, err := logexport.WithAcknowledgement(idle, revision, match[2])
	return err == nil && string(body) == string(canonical)
}

func externalActionAllowed(action, registered, expected string) bool {
	switch action {
	case "status", "reconcile":
		return true
	case "sync", "start", "stop", "disconnect":
		return registered != "" && expected == registered
	}
	return false
}

func inspectExternal(v container.InspectResponse, name string, worker bool, env portainer.EndpointID) (*logexport.ExternalCollector, error) {
	if v.ContainerJSONBase == nil || v.Config == nil || v.HostConfig == nil || v.State == nil ||
		!externalDigest.MatchString(v.ID) || !validCollectorImage(v.Image) || !validCollectorImage(v.Config.Image) || v.Name == "" ||
		v.Config.Labels[collectorLabel] != "" || v.Config.Labels["io.portainer.log-export.helper"] != "" {
		return nil, errors.New("Select an existing external Vector or Agent container")
	}
	if v.HostConfig.PidMode != "" && v.HostConfig.PidMode != "private" {
		return nil, errors.New("External Vector needs a private container PID namespace")
	}
	if worker && v.Config.Labels[workerLabel] != strconv.Itoa(int(env)) {
		return nil, errors.New("Storage policy requires a matching Host storage worker")
	}
	x := &logexport.ExternalCollector{Name: name, ContainerName: strings.TrimPrefix(v.Name, "/"), ImageID: v.Image}
	targets := map[string]*logexport.ExternalMount{"/config": &x.Config, "/var/lib/vector": &x.Data, "/exports": &x.Exports}
	for _, m := range v.HostConfig.Mounts {
		if targets[m.Target] != nil && m.VolumeOptions != nil && m.VolumeOptions.Subpath != "" {
			return nil, errors.New("Mount the entire Vector volume without a subpath")
		}
	}
	socket := false
	for _, m := range v.Mounts {
		if m.Destination == "/var/run/docker.sock" {
			socket = m.Type == mount.TypeBind && (m.Source == "/var/run/docker.sock" || m.Source == "/run/docker.sock" || strings.HasSuffix(m.Source, "/docker.sock"))
		}
		for t := range targets {
			if strings.HasPrefix(m.Destination, t+"/") {
				return nil, errors.New("Remove nested mounts inside the Vector config, data and export directories")
			}
		}
		dest := targets[m.Destination]
		if dest == nil {
			continue
		}
		if dest.Source != "" {
			return nil, errors.New("Duplicate Vector mount")
		}
		switch m.Type {
		case mount.TypeVolume:
			if m.Name == "" {
				return nil, errors.New("Cannot identify the Vector volume")
			}
			dest.Source = m.Name
		case mount.TypeBind:
			if !validCollectorDirectory(m.Source) {
				return nil, errors.New("Use dedicated absolute host directories outside system paths for Vector mounts")
			}
			dest.Source = m.Source
		default:
			return nil, errors.New("Use named volumes or bind mounts for Vector")
		}
		dest.Type, dest.ReadOnly = string(m.Type), !m.RW
	}
	if !socket {
		return nil, errors.New("Mount this Docker host's socket at /var/run/docker.sock")
	}
	if x.Config.Source == "" || x.Data.Source == "" || x.Exports.Source == "" || x.Data.ReadOnly || x.Exports.ReadOnly != worker {
		return nil, errors.New("Mount /config, writable /var/lib/vector and writable /exports (read-only with a storage worker)")
	}
	paths := []logexport.ExternalMount{x.Config, x.Data, x.Exports}
	for i, a := range paths {
		for _, b := range paths[i+1:] {
			if a.Source == b.Source || strings.HasPrefix(a.Source, b.Source+"/") || strings.HasPrefix(b.Source, a.Source+"/") {
				return nil, errors.New("Use separate, non-overlapping Vector config, data and export directories")
			}
		}
	}
	return x, nil
}

func matchesExternal(v container.InspectResponse, reg collectorRegistration, env portainer.EndpointID) bool {
	x, err := inspectExternal(v, reg.External.Name, reg.Storage != nil && reg.Storage.HostWorker, env)
	if err != nil || v.ID != reg.ContainerID || v.Config.Image != reg.InstalledImage {
		return false
	}
	// Docker names are mutable. Always direct operations by canonical ID.
	x.ContainerName = reg.External.ContainerName
	return *x == *reg.External
}

func (h *Handler) connectExternal(ctx context.Context, d *client.Client, ep *portainer.Endpoint, s collectorStatus, action, id string, r *externalRequest) collectorStatus {
	fail := func(msg string) collectorStatus { s.Problem = msg; return s }
	if s.ContainerID != "" || r == nil || !r.valid(action) || !externalDigest.MatchString(id) {
		return fail("Select an unregistered Docker host and the full ID of its running Vector container")
	}
	if ep.Type == portainer.DockerEnvironment && (!pilotCollector(ep.ID) || os.Getenv("PORTAINER_LOG_EXPORT_ROOT") != "" || os.Getenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT") != "") {
		return fail("External Vector requires a Local host without legacy log storage")
	}
	cfg, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil || slices.ContainsFunc(cfg.Rules, func(r logexport.Rule) bool { return r.EnabledBy != 0 }) {
		return fail("Stop existing log rules before connecting external Vector")
	}
	if logAgent(ep) && h.hasLocalWriter(ctx, s.HostID) {
		return fail("Verify and stop the existing Local exports before connecting Vector through an Agent")
	}
	existing, err := d.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", collectorLabel))})
	if err != nil || len(existing) > 0 {
		return fail("Check for an existing managed Vector collector on this Docker host")
	}
	s.Storage, err = logexport.StorageForInstall(os.Getenv("PORTAINER_VECTOR_STORAGE"), ep.ID, s.HostID)
	if err != nil {
		return fail("Check PORTAINER_VECTOR_STORAGE and its environment and Docker host IDs")
	}
	v, err := d.ContainerInspect(ctx, id)
	if err != nil || v.ContainerJSONBase == nil || v.ID != id || v.State == nil || !v.State.Running || v.State.Paused || v.State.Restarting {
		return fail("Select a running container by its exact Docker ID")
	}
	s.External, err = inspectExternal(v, r.Name, s.Storage != nil && s.Storage.HostWorker, ep.ID)
	if err != nil {
		return fail(err.Error())
	}
	s.ContainerID, s.InstalledImage, s.Running, s.HotReload = v.ID, v.Config.Image, true, true
	s.Volume = s.External.Exports.Source
	if s.External.Exports.Type == "bind" {
		s.Volume = "external-" + digestOf([]byte(s.HostID + "\n" + s.Volume))[:24]
	}
	if err = externalVectorProcess(ctx, d, id, false); err != nil {
		return fail(err.Error())
	}
	if err = checkExternalAccess(ctx, d, s.collectorRegistration); err != nil {
		return fail(err.Error())
	}
	target := &dockerApply{d: d, ep: ep.ID, reg: s.collectorRegistration}
	defer target.close()
	file, err := target.read(ctx, "/config/managed.json")
	if err != nil || !externalIdleFile(file) {
		return fail("Use the idle bootstrap in /config/managed.json. Existing custom pipelines must stay in separate files")
	}
	s.FileSHA = digestOf(file)
	if action == "check-external" {
		return s
	}
	if s.FileSHA != r.FileSHA {
		return fail("Vector configuration changed. Check the connection again")
	}
	s.SyncState = "Pending"
	if err := h.registerCollector(ep, s.collectorRegistration); err != nil {
		return fail("Cannot register external Vector. Check Docker host ownership and existing log rules")
	}
	// The first revision is always idle. If the first reload fails, release
	// the claim so a corrected setup can connect again without deleting Vector.
	result := h.applyCollector(ctx, ep, d, s, action, v)
	if result.Problem != "" && result.AppliedRevision == 0 && len(result.PendingRoutes) == 0 {
		if h.unregisterCollector(ep.ID, s.collectorRegistration) != nil {
			result.Problem += ". Cannot release registration. Check the Docker host"
		}
	}
	return result
}

// Do not enter the Docker lifecycle branch for an external registration, even
// during recovery. The Agent and Vector may be running in the same container.
func (h *Handler) manageExternal(ctx context.Context, d *client.Client, ep *portainer.Endpoint, s collectorStatus, action string) collectorStatus {
	fail := func(msg string) collectorStatus { s.Problem = msg; return s }
	v, err := d.ContainerInspect(ctx, s.ContainerID)
	s.Missing = errdefs.IsNotFound(err)
	if !s.Missing && (err != nil || !ownsCollector(v, s.collectorRegistration, ep.ID)) {
		return fail("Cannot verify the registered external container, image and shared mounts")
	}
	if !s.Missing {
		s.External.ContainerName = strings.TrimPrefix(v.Name, "/")
	}
	s.Running = !s.Missing && v.State.Running && !v.State.Paused && !v.State.Restarting
	if action == "disconnect" {
		c, err := logexport.Read(h.DataStore, ep.ID)
		if err != nil || len(s.DailyWorkers) > 0 || slices.ContainsFunc(c.Rules, func(r logexport.Rule) bool { return r.EnabledBy != 0 }) {
			return fail("Disable all export rules and scheduled daily files before disconnecting")
		}
		if !s.Missing {
			_, locked := h.elasticCatalog()[ep.ID]
			if !locked && s.ElasticConnection != nil && s.ElasticConnection.KeyID != "" {
				return fail("Remove the Elasticsearch API key before disconnecting")
			}
			if !externalIdle(s) || !s.Running || v.State.StartedAt != s.StartedAt || externalVectorCurrent(ctx, d, s.ContainerID) != nil {
				return fail("Sync and confirm an idle Vector configuration before disconnecting")
			}
			target := &dockerApply{d: d, ep: ep.ID, reg: s.collectorRegistration}
			defer target.close()
			file, err := target.read(ctx, "/config/managed.json")
			if err != nil || digestOf(file) != s.FileSHA || !externalIdleFile(file) {
				return fail("Cannot confirm the idle Vector file")
			}
			// A previous key removal can have committed while file deletion
			// failed. A server-side catalog may also hide a saved UI key.
			for _, id := range []string{s.ElasticRetiredKey, externalHiddenKey(s, locked)} {
				if id != "" && writeElasticKey(ctx, d, s.collectorRegistration, id, "") != nil {
					return fail("Cannot clear Elasticsearch credentials from external Vector")
				}
			}
		}
		if err := h.unregisterCollector(ep.ID, s.collectorRegistration); err != nil {
			return fail("Could not disconnect external Vector")
		}
		return collectorStatus{collectorRegistration: collectorRegistration{HostID: s.HostID}}
	}
	if s.Missing {
		return fail("External container missing. Disable rules and disconnect before connecting a replacement")
	}
	if !s.Running {
		return fail("Start the external container outside Portainer to resume control")
	}
	if action == "status" {
		if s.LastError != "" {
			return fail(s.LastError)
		}
		if s.StartedAt != v.State.StartedAt {
			s.SyncState = "Verifying"
		}
		if (s.SyncState == "Synced" || s.SyncState == "Paused") && externalVectorCurrent(ctx, d, s.ContainerID) != nil {
			return fail("Cannot confirm the external Vector process. Check the Agent and sync again")
		}
		return s
	}
	if action == "start" && s.Paused {
		if s.SyncState != "Paused" || s.PendingStop {
			return fail("Wait for Vector to confirm the idle configuration before resuming")
		}
		s.Paused = false
		s.DesiredRevision++
		s.SyncState = "Pending"
		if err := h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &s.collectorRegistration); err != nil {
			return fail("Cannot save external Vector routing intent")
		}
	}
	// A new supervisor child resets the Vector reload count even when Docker
	// reports the same container generation. Never recover an older child's ACK.
	if v.State.StartedAt != s.StartedAt || externalVectorCurrent(ctx, d, s.ContainerID) != nil {
		if err := externalVectorProcess(ctx, d, s.ContainerID, false); err != nil {
			return fail(err.Error())
		}
		s.StartedAt, s.AttemptStart, s.ReloadCount = "", "", 0
		if s.SyncState == "Synced" || s.SyncState == "Paused" {
			s.SyncState = "Verifying"
		}
	}
	return h.applyCollector(ctx, ep, d, s, action, v)
}

func externalIdle(s collectorStatus) bool {
	idle, err := logexport.CollectorConfig(nil)
	return err == nil && !s.PendingStop && len(s.StoppingRules) == 0 && len(s.PendingRoutes) == 0 && len(s.ActiveRoutes) == 0 &&
		s.Digest == digestOf(idle) && (s.SyncState == "Paused" || s.SyncState == "Synced") && s.AppliedRevision != 0 && s.AppliedRevision == s.DesiredRevision
}

func externalHiddenKey(s collectorStatus, locked bool) string {
	if locked && s.ElasticConnection != nil {
		return s.ElasticConnection.KeyID
	}
	return ""
}

// Test actual access without creating or replacing files. The file helpers
// produce private (0600) config and key files as container UID 0.
func checkExternalAccess(ctx context.Context, d *client.Client, reg collectorRegistration) error {
	script := `test -S /var/run/docker.sock && test -r /config/managed.json && test ! -L /config/managed.json &&
test -d /var/lib/vector && test -w /var/lib/vector && test ! -L /var/lib/vector/portainer-ack &&
test ! -L /var/lib/vector/portainer-process && test -d /exports`
	if reg.Storage == nil || !reg.Storage.HostWorker {
		script += " && test -w /exports"
	}
	code, err := collectorExec(ctx, d, reg.ContainerID, container.ExecOptions{Cmd: []string{"/bin/sh", "-ec", script}})
	if err != nil || code != 0 {
		return errors.New("Check the Docker socket, readable managed.json and writable data and export mounts")
	}
	id, closeHelper, err := newCollectorHelper(ctx, d, &container.Config{
		Image: reg.External.ImageID, Entrypoint: []string{"/bin/sh", "-ec"},
		Cmd: []string{`test "$(id -u)" = 0 && test -w /config && command -v sha256sum >/dev/null && vector --version >/dev/null`},
	}, collectorMount(reg, false, false))
	if err != nil {
		return errors.New("Cannot verify the shared Vector config mount")
	}
	defer closeHelper()
	if runCollectorHelper(ctx, d, id, nil) != nil {
		return errors.New("Use an image with container UID 0, /bin/sh, vector, sha256sum and a writable config directory for the helper")
	}
	return nil
}
