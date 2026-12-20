package stacks

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/mount"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/crypto"
	dc "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/portainer/portainer/api/stacks/logsync"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/stretchr/testify/require"
)

const dailyID = "33dbde2d-a588-425a-b081-455da435c2be"

func dailyFixture(t *testing.T, reg collectorRegistration) (*Handler, *portainer.Endpoint, dailyChange) {
	t.Helper()
	h, db, _, ep := managedFixture(t)
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &reg))
	r := logexport.Rule{ID: dailyID, Version: 2, SourceID: "stack/1/123", Definition: logexport.Definition{
		Service: "postgres", DestinationID: "orders", Path: "app-a", Format: logexport.Format{Codec: "JSONL", Separator: ","},
	}}
	cfg := logexport.Config{Version: 3, Rules: []logexport.Rule{r}, Destinations: []logexport.Destination{{ID: "orders", Kind: "Host"}}}
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, []byte("1"), &cfg))
	c := dailyChange{
		Action: "preview", HostID: reg.HostID, CollectorID: reg.ContainerID, Service: "postgres", RuleVersion: 2, Date: "2024-01-03",
		Settings: logsync.Settings{Timezone: "Asia/Ho_Chi_Minh", Pattern: "postgres_{yyyyMMdd}.log", At: "00:15",
			Left: logsync.Trim{Mode: "custom", Characters: " ["}, Right: logsync.Trim{Mode: "custom", Characters: " ]!"}},
	}
	return h, ep, c
}

func callDaily(t *testing.T, h *Handler, c *dailyChange, admin bool, code int) string {
	t.Helper()
	method, body := "GET", ""
	if c != nil {
		method = "POST"
		raw, err := json.Marshal(c)
		require.NoError(t, err)
		body = string(raw)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, operatorRequest(method, "/stacks/log-mappings/daily?environmentId=1&ruleId="+dailyID, body, admin))
	require.Equal(t, code, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	return w.Body.String()
}

func TestDailyAccessAndPreview(t *testing.T) {
	reg := collectorRegistration{HostID: "host-1", ContainerID: "vector", Volume: "exports"}
	h, ep, c := dailyFixture(t, reg)
	h.DockerClientFactory = nil
	c.Sample = " [[hello [there]!]] "
	callDaily(t, h, nil, false, 403)
	callDaily(t, h, &c, false, 403)
	update := func() {
		t.Helper()
		require.NoError(t, h.DataStore.Connection().DeleteObject(logexport.Bucket, collectorKey(ep.ID)))
		require.NoError(t, h.DataStore.Endpoint().UpdateEndpoint(ep.ID, ep))
		require.NoError(t, h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &reg))
	}
	for _, agent := range []bool{false, true} {
		if agent {
			ep.Type, ep.URL = portainer.AgentOnDockerEnvironment, "tcp://host:9001"
			update()
		}
		require.Contains(t, callDaily(t, h, nil, true, 200), "Disabled")
		require.JSONEq(t, `{"Filename":"postgres_20240103.log","Line":"hello [there","From":"2024-01-02T17:00:00Z","Until":"2024-01-03T17:00:00Z"}`, callDaily(t, h, &c, true, 200))
	}
	c.Service = "web"
	callDaily(t, h, &c, true, 400)
	c.Service = "postgres"
	c.Settings.Pattern = "../{YYYYMMDD}"
	callDaily(t, h, &c, true, 400)
	c.Settings.Pattern = "a_{YYYYMMDD}.log"
	c.RuleVersion++
	callDaily(t, h, &c, true, 409)
	c.RuleVersion--
	c.Action = "enable"
	c.CollectorID = "stale"
	callDaily(t, h, &c, true, 409)
	ep.Type = portainer.EdgeAgentOnDockerEnvironment
	ep.EdgeID = "edge"
	update()
	callDaily(t, h, nil, true, 403)
}

func TestDailyWorkerMountsAndOwnership(t *testing.T) {
	reg := collectorRegistration{Volume: "exports"}
	const out = "/srv/logs/daily"
	for _, p := range []string{"/", "relative", "/var/lib/docker/volumes/export", "/srv/test/../logs", "/srv/archive/dir", "/srv/archive", "/etc/logs", "/proc/1", "/srv/logs\n"} {
		require.False(t, validCollectorDirectory(p, "/srv/archive"), p)
	}
	j := logsync.Job{Codec: "JSONL", Settings: logsync.Settings{Pattern: "db_{YYYY}{MM}{DD}.jsonl"}}
	reg.Storage = &logexport.CollectorStorage{HostWorker: true}
	cfg, host, err := dailyContainer(reg, dailyID, "image", out, j, "")
	require.NoError(t, err)
	require.Equal(t, "65532:65532", cfg.User)
	require.Equal(t, dailyID, cfg.Labels[dailyLabel])
	require.Equal(t, "true", cfg.Labels["io.portainer.log-export.exclude"])
	require.Equal(t, "none", string(host.NetworkMode))
	require.True(t, host.ReadonlyRootfs)
	require.Len(t, host.Mounts, 2)
	require.Equal(t, mount.TypeVolume, host.Mounts[0].Type)
	require.True(t, host.Mounts[0].ReadOnly)
	require.Equal(t, "exports", host.Mounts[0].Source)
	require.Equal(t, mount.Mount{Type: mount.TypeBind, Source: out, Target: "/daily"}, host.Mounts[1])
	reg.Storage = nil
	reg.LocalExportRoot = "/srv/archive"
	_, host, err = dailyContainer(reg, dailyID, "image", out, j, "")
	require.NoError(t, err)
	require.Equal(t, mount.Mount{Type: mount.TypeBind, Source: "/srv/archive", Target: "/archive", ReadOnly: true}, host.Mounts[0])
	reg.DailyWorkers = map[string]logsync.Schedule{dailyID: {Output: out, Settings: logsync.Settings{Pattern: "db_{YYYYMMDD}.{ext}"}}}
	rules := logexport.Config{Rules: []logexport.Rule{{ID: dailyID, Definition: logexport.Definition{Format: logexport.Format{Codec: "JSONL"}}}}}
	require.Error(t, checkDailyCollision(reg, rules, "other", out, j))
	require.NoError(t, checkDailyCollision(reg, rules, "other", out+"-2", j))
	h, ep, _ := dailyFixture(t, reg)
	for _, a := range []string{"save", "delete"} {
		_, err := h.commitLogChange(t.Context(), ep, logDetails{logEnvironment: logEnvironment{ID: ep.ID}}, logexport.Change{ID: dailyID, Action: a}, logSource{})
		require.ErrorContains(t, err, "disable scheduled")
	}
}

func TestExternalDailyArchiveAndProtectedMounts(t *testing.T) {
	reg := collectorRegistration{
		Volume: "external-abc",
		External: &logexport.ExternalCollector{
			Config:  logexport.ExternalMount{Type: "bind", Source: "/srv/vector/config", ReadOnly: true},
			Data:    logexport.ExternalMount{Type: "bind", Source: "/srv/vector/data"},
			Exports: logexport.ExternalMount{Type: "bind", Source: "/srv/vector/exports"},
		},
	}
	job := logsync.Job{Archive: reg.Volume}
	for _, dir := range []string{"/srv/vector", "/srv/vector/config", "/srv/vector/data", "/srv/vector/exports", "/srv/vector/config/daily", "/srv/vector/data/daily", "/srv/vector/exports/daily"} {
		_, _, err := dailyContainer(reg, dailyID, "image", dir, job, "")
		require.Error(t, err, dir)
	}
	const output = "/srv/vector/exports-daily"
	cfg, host, err := dailyContainer(reg, dailyID, "image", output, job, "")
	require.NoError(t, err)
	require.Equal(t, reg.Volume, cfg.Labels["io.portainer.log-sync.archive"])
	require.Equal(t, []mount.Mount{
		{Type: mount.TypeBind, Source: "/srv/vector/exports", Target: "/archive", ReadOnly: true},
		{Type: mount.TypeBind, Source: output, Target: "/daily"},
	}, host.Mounts)

	reg.Volume = "custom-archive"
	job.Archive = reg.Volume
	reg.External.Exports = logexport.ExternalMount{Type: "volume", Source: reg.Volume}
	_, host, err = dailyContainer(reg, dailyID, "image", output, job, "")
	require.NoError(t, err)
	require.Equal(t, mount.Mount{Type: mount.TypeVolume, Source: reg.Volume, Target: "/archive", ReadOnly: true, VolumeOptions: &mount.VolumeOptions{NoCopy: true}}, host.Mounts[0])
	_, _, err = dailyContainer(reg, dailyID, "image", "/srv/vector/data", job, "")
	require.Error(t, err)
}

// Isolated Linux daemon only. A stopped fixture provides the three registered
// mounts, and the real worker reads an hourly archive created before startup.
func TestDailyLive(t *testing.T) {
	image := os.Getenv("TEST_DAILY_SYNC_IMAGE")
	if image == "" {
		t.Skip("requires an isolated Linux Docker daemon and a preloaded logsync image")
	}
	fips.InitFIPS(false)
	t.Setenv("PORTAINER_LOG_SYNC_IMAGE", image)
	run := func(args ...string) string {
		t.Helper()
		b, err := exec.Command("docker", args...).CombinedOutput()
		require.NoError(t, err, string(b))
		return strings.TrimSpace(string(b))
	}
	vol := "portainer-test-" + uuid.NewString()
	id := run("create", "--pull=never", "--name", collectorName, "--network=none", "--label", collectorLabel+"=1",
		"-v", vol+":/exports", "-v", vol+"-config:/config:ro", "-v", vol+"-data:/var/lib/vector", "--entrypoint", "/logsync", image)
	t.Cleanup(func() { run("rm", "-f", id); run("volume", "rm", vol, vol+"-config", vol+"-data") })
	reg := collectorRegistration{ContainerID: id, HostID: run("info", "--format", "{{.ID}}"), Volume: vol, InstalledImage: image}
	h, ep, c := dailyFixture(t, reg)
	if agent := os.Getenv("TEST_DAILY_SYNC_AGENT"); agent != "" {
		agentID := run("run", "--pull=never", "-d", "-p", "127.0.0.1::9001", "-v", "/var/run/docker.sock:/var/run/docker.sock:ro", agent)
		t.Cleanup(func() { run("rm", "-f", agentID) })
		ep.URL = "tcp://" + run("port", agentID, "9001/tcp")
		ep.Type = portainer.AgentOnDockerEnvironment
		ep.TLSConfig.TLS, ep.TLSConfig.TLSSkipVerify = true, true
		require.NoError(t, h.DataStore.Connection().DeleteObject(logexport.Bucket, collectorKey(ep.ID)))
		require.NoError(t, h.DataStore.Endpoint().UpdateEndpoint(ep.ID, ep))
		require.NoError(t, h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &reg))
		time.Sleep(2 * time.Second)
	}
	ss := crypto.NewECDSAService("")
	_, _, err := ss.GenerateKeyPair()
	require.NoError(t, err)
	h.DockerClientFactory = dc.NewClientFactory(ss, nil)
	day := time.Now().UTC().AddDate(0, 0, -1)
	c.Settings.Timezone = "UTC"
	c.Settings.EveryMinutes = 15
	c.Date = day.Format(time.DateOnly)
	c.Output = os.Getenv("TEST_DAILY_SYNC_OUTPUT")
	if c.Output == "" {
		c.Output = t.TempDir()
		require.NoError(t, os.Chmod(c.Output, 0700))
	}
	src := t.TempDir()
	hour := filepath.Join(src, "env-1/host-orders/stack-1/app-a/postgres/rule-"+dailyID+"/v2", day.Format("2006/01/02"), "04.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(hour), 0700))
	require.NoError(t, os.WriteFile(hour, []byte("  [1]  \n[2]\n"), 0600))
	// docker cp on a rootless daemon can retain the invoking user's UID.
	require.NoError(t, os.Chmod(hour, 0644))
	for dir := filepath.Dir(hour); dir != src; dir = filepath.Dir(dir) {
		require.NoError(t, os.Chmod(dir, 0755))
	}
	run("cp", src+"/.", id+":/exports/")
	c.Action = "enable"
	var saved dailyStatus
	require.NoError(t, json.Unmarshal([]byte(callDaily(t, h, &c, true, 200)), &saved))
	require.NotNil(t, saved.Schedule)
	c.WorkerID = saved.Schedule.WorkerID
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", c.WorkerID).Run() })
	var status dailyStatus
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		require.NoError(t, json.Unmarshal([]byte(callDaily(t, h, nil, true, 200)), &status))
		if status.Report != nil {
			break
		}
	}
	require.NotNil(t, status.Report)
	require.Equal(t, "running", status.State)
	require.Len(t, status.Report.Results, 3)
	require.Equal(t, "Published", status.Report.Results[1].Status, "%+v", status.Report)
	name := "postgres_" + day.Format("20060102") + ".log"
	file := filepath.Join(t.TempDir(), name)
	run("cp", c.WorkerID+":/daily/"+name, file)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "1\n2\n", string(data))
	c.Action = "sync"
	require.Contains(t, callDaily(t, h, &c, true, 200), "Unchanged")
	c.Action = "disable"
	require.Contains(t, callDaily(t, h, &c, true, 200), "Disabled")
	require.Contains(t, callDaily(t, h, nil, true, 200), "Disabled")
	require.Empty(t, run("ps", "-aq", "--filter", "id="+c.WorkerID))
}
