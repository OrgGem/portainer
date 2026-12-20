package stacks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/portainer/portainer/api/stacks/logsync"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/rs/zerolog/log"
)

const dailyLabel = "io.portainer.log-sync.rule"

type dailyChange struct {
	Action, HostID, CollectorID, WorkerID string
	Output, Service, Date, Sample         string
	RuleVersion                           int
	Settings                              logsync.Settings
}

type dailyStatus struct {
	HostID, CollectorID, State string
	WorkerUID                  string
	Schedule                   *logsync.Schedule
	Report                     *logsync.Report
}

func dailyDirectory(ep *portainer.Endpoint, rule logexport.Rule, service string) (string, error) {
	source := strings.Split(rule.SourceID, "/")
	target := exportTarget{endpoint: ep, rule: rule}
	switch {
	case len(source) == 3 && source[0] == "stack":
		id, err := strconv.Atoi(source[1])
		if err != nil || id <= 0 || !composeServiceName.MatchString(service) || rule.Definition.Service != "" && rule.Definition.Service != service {
			return "", errors.New("choose a matching Compose service")
		}
		target.stack = &portainer.Stack{ID: portainer.StackID(id)}
		target.replica.Service = service
	case len(source) == 2 && source[0] == "container" && service == "" && len(source[1]) == 64:
		target.replica.ID = source[1]
	default:
		return "", errors.New("invalid Host rule source")
	}
	return target.directory(), nil
}

func validCollectorDirectory(p string, protected ...string) bool {
	if len(p) > 1024 || !path.IsAbs(p) || path.Clean(p) != p || !utf8.ValidString(p) || strings.ContainsAny(p, "\x00\n\r") || strings.Count(p, "/") < 2 {
		return false
	}
	roots := []string{"/dev", "/etc", "/sys", "/proc", "/run", "/var/run", "/var/lib/docker", "/var/lib/containerd", "/root", "/usr", "/boot", "/bin", "/sbin"}
	for _, root := range append(roots, protected...) {
		if root != "" && (root == p || strings.HasPrefix(p, root+"/") || strings.HasPrefix(root, p+"/")) {
			return false
		}
	}
	return true
}

func dailyUID(reg collectorRegistration) string {
	if reg.Storage != nil && reg.Storage.HostWorker {
		return "65532"
	}
	return "0"
}

// The daily worker is independent of the Vector process. Its read-only source
// must exactly match the registered export mount, even after image maintenance.
func dailyContainer(reg collectorRegistration, ruleID, image, output string, job logsync.Job, mode string) (*container.Config, *container.HostConfig, error) {
	archive, err := archiveReaderMount(reg)
	if err != nil {
		return nil, nil, err
	}
	protected := []string{archive.Source}
	if ext := reg.External; ext != nil {
		protected = append(protected, ext.Config.Source, ext.Data.Source)
	}
	if !validCollectorDirectory(output, protected...) {
		return nil, nil, errors.New("choose a separate existing absolute directory on the Docker host")
	}
	uid := dailyUID(reg)
	raw, err := json.Marshal(job)
	if err != nil {
		return nil, nil, err
	}
	cfg := &container.Config{Image: image, User: uid + ":" + uid, Entrypoint: []string{"/logsync"}, Cmd: []string{string(raw), mode}, Labels: map[string]string{
		"io.portainer.log-export.exclude": "true",
		"io.portainer.log-export.helper":  "true",
		dailyLabel:                        ruleID, "io.portainer.log-sync.archive": reg.Volume,
	}}
	host := &container.HostConfig{
		Mounts:         []mount.Mount{archive, {Type: mount.TypeBind, Source: output, Target: "/daily"}},
		ReadonlyRootfs: true, NetworkMode: "none", CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "1m", "max-file": "2"}},
	}
	return cfg, host, nil
}

func dailyReport(ctx context.Context, d *client.Client, id string) (*logsync.Report, error) {
	stream, err := d.ContainerLogs(ctx, id, container.LogsOptions{ShowStdout: true, Tail: "1"})
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	var b bytes.Buffer
	var report logsync.Report
	if _, err = stdcopy.StdCopy(&b, io.Discard, io.LimitReader(stream, 32768)); err != nil || json.Unmarshal(b.Bytes(), &report) != nil || len(report.Results) == 0 {
		return nil, errors.New("daily sync report unavailable")
	}
	return &report, nil
}

func runDailyOnce(ctx context.Context, d *client.Client, cfg *container.Config, host *container.HostConfig, onCreated func()) (*logsync.Report, error) {
	created, err := d.ContainerCreate(ctx, cfg, host, nil, nil, "")
	if err != nil {
		return nil, errors.New("cannot mount the host directory, check that it exists on the selected Docker host")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := d.ContainerRemove(cleanup, created.ID, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
			log.Warn().Str("container", created.ID).Msg("Cannot remove daily file helper")
		}
	}()
	if onCreated != nil {
		onCreated()
	}
	runErr := runCollectorHelper(ctx, d, created.ID, nil)
	report, err := dailyReport(ctx, d, created.ID)
	if err != nil || len(report.Results) != 1 {
		if runErr != nil {
			return nil, errors.New("daily worker failed to run. Check the image, bind mount, permissions and timeout")
		}
		return nil, errors.New("daily sync report unavailable. Verify the worker image and Docker logs")
	}
	if report.Results[0].Problem != "" {
		return nil, errors.New(report.Results[0].Problem)
	}
	if runErr != nil {
		return nil, errors.New("worker did not confirm completion")
	}
	return report, nil
}

func inspectDaily(ctx context.Context, d *client.Client, reg collectorRegistration, id string, s logsync.Schedule) (container.InspectResponse, error) {
	v, err := d.ContainerInspect(ctx, s.WorkerID)
	if err != nil {
		return v, err
	}
	if v.ContainerJSONBase == nil || v.Config == nil || v.State == nil || v.ID != s.WorkerID || v.Config.Labels[dailyLabel] != id || v.Config.Labels["io.portainer.log-sync.archive"] != reg.Volume {
		return v, errors.New("daily worker changed")
	}
	return v, nil
}

func checkDailyCollision(reg collectorRegistration, rules logexport.Config, id, output string, job logsync.Job) error {
	// Resolve {ext} on both sides so a literal extension cannot silently
	// shadow an existing schedule. File manifests also guard historical files.
	day := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	for other, schedule := range reg.DailyWorkers {
		if other == id || schedule.Output != output {
			continue
		}
		for _, r := range rules.Rules {
			if r.ID == other && schedule.Settings.Filename(day, r.Definition.Format.Codec) == job.Filename(day, job.Codec) {
				return errors.New("another rule uses this daily filename in the same directory")
			}
		}
	}
	return nil
}

// GET returns the schedule for one rule. POST previews a sample, enables or
// disables that schedule, or runs one calendar day from the same Host archive.
func (h *Handler) logDaily(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	actor, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil || !actor.IsAdmin {
		return httperror.Forbidden("Administrator required", nil)
	}
	env, err := strconv.Atoi(r.URL.Query().Get("environmentId"))
	id := r.URL.Query().Get("ruleId")
	if err != nil || env < 1 || uuid.Validate(id) != nil {
		return httperror.BadRequest("Select a Host rule", nil)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(portainer.EndpointID(env))
	if err != nil || !logEnvironmentSupported(ep) || ep.Type == portainer.EdgeAgentOnDockerEnvironment || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Local or Agent Docker access required", nil)
	}
	var change dailyChange
	if r.Method == http.MethodPost {
		if decodeControlPayload(w, r, &change, 16384) != nil || !slices.Contains([]string{"preview", "enable", "disable", "sync"}, change.Action) {
			return httperror.BadRequest("Invalid daily sync settings", nil)
		}
	} else {
		change.Action = "status"
	}
	lock := h.collectorLock(ep.ID)
	lock.Lock()
	locked := true
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()
	reg, err := h.registration(ep.ID)
	if err != nil || reg.HostID == "" || reg.ContainerID == "" {
		return httperror.Conflict("Install or connect Vector first", nil)
	}
	scheduled, exists := reg.DailyWorkers[id]
	status := dailyStatus{HostID: reg.HostID, CollectorID: reg.ContainerID, WorkerUID: dailyUID(reg), State: "Disabled"}
	if exists {
		status.Schedule = &scheduled
	}
	if change.Action == "status" {
		lock.Unlock()
		locked = false
		if !exists {
			return response.JSON(w, status)
		}
	}
	var job logsync.Job
	var rulesVersion int
	if change.Action != "disable" && change.Action != "status" {
		cfg, err := logexport.Read(h.DataStore, ep.ID)
		i := slices.IndexFunc(cfg.Rules, func(rule logexport.Rule) bool { return rule.ID == id })
		if err != nil || i < 0 || !cfg.HostRule(cfg.Rules[i]) || change.RuleVersion != cfg.Rules[i].Version {
			return httperror.Conflict("Host rule changed. Reload before syncing", nil)
		}
		rulesVersion = cfg.Version
		rule := cfg.Rules[i]
		dir, err := dailyDirectory(ep, rule, change.Service)
		if err != nil {
			return httperror.BadRequest(err.Error(), nil)
		}
		job = logsync.Job{Settings: change.Settings, Archive: reg.Volume, Directory: dir, Codec: rule.Definition.Format.Codec, Separator: rule.Definition.Format.Separator}
		if err = job.Validate(); err != nil {
			return httperror.BadRequest(err.Error(), nil)
		}
		if err = checkDailyCollision(reg, cfg, id, change.Output, job); err != nil {
			return httperror.Conflict(err.Error(), nil)
		}
		if change.Action == "preview" || change.Action == "sync" {
			day, err := job.Day(change.Date, time.Now())
			if err != nil {
				return httperror.BadRequest(err.Error(), nil)
			}
			if change.Action == "preview" {
				if len(change.Sample) > 4096 || strings.ContainsAny(change.Sample, "\r\n") {
					return httperror.BadRequest("Preview one line up to 4096 bytes", nil)
				}
				line, err := job.Transform(change.Sample)
				if err != nil {
					return httperror.BadRequest(err.Error(), nil)
				}
				return response.JSON(w, map[string]string{"Filename": job.Filename(day, job.Codec), "Line": line, "From": day.UTC().Format(time.RFC3339), "Until": day.AddDate(0, 0, 1).UTC().Format(time.RFC3339)})
			}
		}
	}
	if change.Action != "status" {
		if change.HostID != reg.HostID || change.CollectorID != reg.ContainerID || change.WorkerID != scheduled.WorkerID || reg.ImageChange != nil {
			return httperror.Conflict("Refresh the current collector and schedule", nil)
		}
		log.Info().Int("environment", env).Int("actor", int(actor.UserID)).Str("rule", id).Str("action", change.Action).Msg("Daily log sync request")
	}
	baseCtx := r.Context()
	if change.Action != "status" {
		baseCtx = context.WithoutCancel(baseCtx)
	}
	timeout := 90 * time.Second
	ctx, cancel := context.WithTimeout(baseCtx, timeout)
	defer cancel()
	if h.DockerClientFactory == nil {
		return httperror.Conflict("Docker unavailable", nil)
	}
	d, err := h.DockerClientFactory.CreateClient(ep, "", &timeout)
	if err != nil {
		return httperror.Conflict("Docker unavailable", nil)
	}
	defer d.Close()
	info, err := d.Info(ctx)
	if err != nil || info.ID != reg.HostID || info.OSType != "linux" || info.Swarm.LocalNodeState != "inactive" {
		return httperror.Conflict("Check the registered Linux Docker Standalone host", nil)
	}
	save := func() error {
		return h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &reg)
	}
	if change.Action == "disable" || change.Action == "status" {
		if !exists {
			return httperror.Conflict("Schedule no longer registered", nil)
		}
		v, err := inspectDaily(ctx, d, reg, id, scheduled)
		missing := errdefs.IsNotFound(err)
		if err != nil && !missing {
			return httperror.Conflict("Cannot verify daily sync worker", nil)
		}
		if change.Action == "status" {
			status.State = "Missing"
			if !missing {
				status.State = v.State.Status
				status.Report, _ = dailyReport(ctx, d, v.ID)
			}
			return response.JSON(w, status)
		}
		if !missing && d.ContainerRemove(ctx, v.ID, container.RemoveOptions{Force: true}) != nil {
			return httperror.Conflict("Cannot stop daily sync worker", nil)
		}
		delete(reg.DailyWorkers, id)
		if save() != nil {
			return httperror.Conflict("Cannot clear schedule, retry disable", nil)
		}
		status.Schedule = nil
		return response.JSON(w, status)
	}
	if exists && (change.Action == "enable" || change.Settings != scheduled.Settings || change.Output != scheduled.Output || change.Service != scheduled.Service) {
		return httperror.Conflict("Disable the existing schedule before changing it", nil)
	}
	if reg.LocalExportRoot != "" && (reg.Migration != localManaged || reg.ReturnAt != 0 || !h.localReady(reg)) {
		return httperror.Conflict("Finish the local collector handoff first", nil)
	}
	v, err := d.ContainerInspect(ctx, reg.ContainerID)
	if err != nil || !ownsCollector(v, reg, ep.ID) {
		return httperror.Conflict("Cannot verify the Vector archive mount", nil)
	}
	image := os.Getenv("PORTAINER_LOG_SYNC_IMAGE")
	if image == "" {
		image = "orggem/portainer-logsync:local"
	}
	cfg, host, err := dailyContainer(reg, id, image, change.Output, job, change.Date)
	if err != nil {
		return httperror.BadRequest(err.Error(), nil)
	}
	if change.Action == "enable" {
		cfg.Cmd[1] = ""
	}
	// Do not block Vector control operations on a registry pull.
	lock.Unlock()
	locked = false
	if ensureImageWithAuth(ctx, d, h.DataStore, image) != nil {
		return httperror.Conflict("Daily sync image unavailable. Check PORTAINER_LOG_SYNC_IMAGE on Portainer", nil)
	}
	lock.Lock()
	locked = true
	current, err := h.registration(ep.ID)
	if err != nil || current.HostID != reg.HostID || current.ContainerID != reg.ContainerID || current.ImageChange != nil ||
		current.Volume != reg.Volume || current.LocalExportRoot != reg.LocalExportRoot || current.ReturnAt != reg.ReturnAt ||
		current.Migration != reg.Migration || current.DailyWorkers[id] != scheduled {
		return httperror.Conflict("Collector changed during daily sync setup. Refresh and retry", nil)
	}
	// An external supervisor can replace its container during the image pull.
	if current.External != nil {
		v, err = d.ContainerInspect(ctx, current.ContainerID)
		if err != nil || !ownsCollector(v, current, ep.ID) {
			return httperror.Conflict("External Vector changed during daily sync setup. Refresh and retry", nil)
		}
		// Docker can keep named volumes outside /var/lib/docker. Their host
		// mount points are only available from the live inspection.
		for _, m := range v.Mounts {
			if m.Type == mount.TypeVolume && !validCollectorDirectory(change.Output, m.Source) {
				return httperror.BadRequest("Choose a daily directory outside the collector volumes", nil)
			}
		}
	}
	if !archiveVolumeAvailable(ctx, d, host.Mounts[0]) {
		return httperror.Conflict("Archive volume unavailable", nil)
	}
	reg = current
	rules, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil || rules.Version != rulesVersion || checkDailyCollision(reg, rules, id, change.Output, job) != nil {
		return httperror.Conflict("Log settings changed. Refresh and retry", nil)
	}
	var release func()
	if change.Action == "sync" {
		// The helper pins its source mount and version on creation.
		release = func() {
			lock.Unlock()
			locked = false
		}
	}
	report, err := runDailyOnce(ctx, d, cfg, host, release)
	if err != nil {
		return httperror.Conflict(err.Error(), nil)
	}
	if change.Action == "sync" {
		status.Report = report
		return response.JSON(w, status)
	}
	cfg.Cmd[1] = "schedule"
	host.RestartPolicy.Name = container.RestartPolicyUnlessStopped
	created, err := d.ContainerCreate(ctx, cfg, host, nil, nil, fmt.Sprintf("portainer-logsync-%d-%s", env, id))
	if err != nil {
		return httperror.Conflict("Cannot create daily sync worker. Check for an existing worker", nil)
	}
	scheduled = logsync.Schedule{Settings: change.Settings, Output: change.Output, Service: change.Service, RuleVersion: change.RuleVersion, WorkerID: created.ID}
	if reg.DailyWorkers == nil {
		reg.DailyWorkers = make(map[string]logsync.Schedule)
	}
	reg.DailyWorkers[id] = scheduled
	if save() != nil {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = d.ContainerRemove(cleanup, created.ID, container.RemoveOptions{})
		return httperror.Conflict("Cannot save daily sync registration", nil)
	}
	if d.ContainerStart(ctx, created.ID, container.StartOptions{}) != nil {
		return httperror.Conflict("Schedule saved but start unconfirmed. Refresh and check the worker", nil)
	}
	status.State = "Started"
	status.Schedule = &scheduled
	return response.JSON(w, status)
}
