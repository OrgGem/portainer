package stacks

import (
	"context"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/crypto"
	dc "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func TestCollectorMigrationBlockers(t *testing.T) {
	t.Setenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT", "")
	c := logexport.Config{Rules: []logexport.Rule{{EnabledBy: 2, Definition: logexport.Definition{DestinationID: "a"}}}, Destinations: []logexport.Destination{{ID: "a", Kind: "Host"}}}
	var report localReport
	report.inspectRules(c)
	require.Empty(t, report.Blockers)
	c.Destinations[0].Kind = "S3"
	report.inspectRules(c)
	require.NotEmpty(t, report.Blockers)
	report = localReport{}
	c.Rules = nil
	t.Setenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT", "/buffers")
	report.inspectRules(c)
	require.NotEmpty(t, report.Blockers)
	h := &Handler{}
	s := collectorStatus{collectorRegistration: collectorRegistration{LocalExportRoot: "/original", Migration: localReview}}
	require.Empty(t, h.localRoutes(&s, []logexport.CollectorRoute{{}}))
	require.True(t, s.QuotaSuspended)
}

// Opt in only on a disposable Linux daemon with a private, empty export
// directory shared with this test process. The source emits "local-N" lines.
func TestCollectorLocalHandoffLive(t *testing.T) {
	source := os.Getenv("TEST_HANDOFF_SOURCE")
	if source == "" {
		t.Skip("requires an isolated Docker daemon and numbered log source")
	}
	fips.InitFIPS(false)
	h, db, _, ep := managedFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	t.Setenv("PORTAINER_VECTOR_HOT_RELOAD", strconv.Itoa(int(ep.ID)))
	root := os.Getenv("PORTAINER_LOG_EXPORT_ROOT")
	files, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, files)
	ss := crypto.NewECDSAService("")
	_, _, err = ss.GenerateKeyPair()
	require.NoError(t, err)
	h.DockerClientFactory = dc.NewClientFactory(ss, nil)
	d, err := h.DockerClientFactory.CreateClient(ep, "", nil)
	require.NoError(t, err)
	defer func() { _ = d.Close() }()
	info, err := d.Info(ctx)
	require.NoError(t, err)
	u := &portainer.User{Username: "review", Role: portainer.AdministratorRole}
	require.NoError(t, db.User().Create(u))
	if u.ID != 2 {
		user := &portainer.User{Username: "manual", Role: portainer.AdministratorRole}
		require.NoError(t, db.User().Create(user))
		require.EqualValues(t, 2, user.ID)
	}
	rule := logexport.Rule{ID: "6ba7b810-9dad-41d1-80b4-00c04fd430c8", SourceID: "container/" + source, Version: 1, EnabledBy: u.ID, EnabledAt: time.Now().UnixNano(), Definition: logexport.Definition{
		DestinationID: "12345678-1234-4321-8432-000000000000", Path: "handoff", Stream: "both", Parser: "text", Format: logexport.Format{Codec: "JSONL", Separator: ",", Fields: []logexport.Field{{Source: "message", Name: "line", Type: "string", Enabled: true}}},
	}}
	c := logexport.Config{Version: 1, Rules: []logexport.Rule{rule}, Destinations: []logexport.Destination{{ID: rule.Definition.DestinationID, Name: "test", Kind: "Host"}}}
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, []byte("1"), &c))
	h.StartLogExports(ctx)
	require.NotNil(t, h.exports)
	read := func() []int {
		var ids []int
		err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil || !strings.HasSuffix(path, ".jsonl") || strings.Contains(path, "/manual/") {
				return err
			}
			if !strings.Contains(path, "/env-1/host-"+rule.Definition.DestinationID+"/container-"+source+"/handoff/rule-"+rule.ID+"/v1/") {
				return fmt.Errorf("unexpected partition %s", path)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for row := range strings.Lines(string(b)) {
				if !strings.HasSuffix(row, "\n") {
					continue
				}
				var data struct {
					Line string `json:"line"`
				}
				if err := json.Unmarshal([]byte(row), &data); err != nil {
					return err
				}
				n, err := strconv.Atoi(strings.TrimPrefix(data.Line, "local-"))
				if err != nil {
					return err
				}
				ids = append(ids, n)
			}
			return nil
		})
		if err != nil {
			t.Errorf("read export: %v", err)
		}
		return ids
	}
	wait := func(after int) {
		require.Eventually(t, func() bool { return len(read()) >= after+4 }, 12*time.Second, 250*time.Millisecond)
	}
	call := func(path string, req any) []byte {
		t.Helper()
		body, err := json.Marshal(req)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest("POST", "/stacks/log-mappings/"+path, string(body), true))
		require.Equal(t, 200, w.Code, w.Body.String())
		return w.Body.Bytes()
	}
	verifyHistory := func(ids []int) int {
		t.Helper()
		body := call("runtime?environmentId=1&ruleId="+rule.ID, jobOptions{Version: c.Version, ContainerID: source, From: time.Unix(0, rule.EnabledAt), Until: time.Now()})
		var requested, job exportJob
		require.NoError(t, json.Unmarshal(body, &requested))
		require.Eventually(t, func() bool {
			h.exports.mu.Lock()
			defer h.exports.mu.Unlock()
			job = h.exports.status[rule.ID].Job
			return job.ID == requested.ID && job.State != "Running"
		}, 10*time.Second, 100*time.Millisecond)
		require.Equal(t, "Completed", job.State, job.Problem)
		b, err := os.ReadFile(filesystem.JoinPaths(root, job.LastPath))
		require.NoError(t, err)
		rows := map[int]bool{}
		for row := range strings.Lines(string(b)) {
			var data struct {
				Line string `json:"line"`
			}
			require.NoError(t, json.Unmarshal([]byte(row), &data))
			n, err := strconv.Atoi(strings.TrimPrefix(data.Line, "local-"))
			require.NoError(t, err)
			rows[n] = true
		}
		for n := ids[0]; n <= ids[len(ids)-1]; n++ {
			require.True(t, rows[n], "missing from retained Docker history: %d", n)
		}
		return ids[len(ids)-1] - ids[0] + 1 - len(ids)
	}
	wait(0)
	check := h.manageCollector(ctx, ep, "preflight", info.ID)
	require.Empty(t, check.Problem)
	require.NotNil(t, check.Preflight)
	require.Empty(t, check.Preflight.Blockers)
	require.Equal(t, 1, check.Preflight.Routes)
	started := time.Now()
	s := h.manageCollector(ctx, ep, "migrate", info.ID)
	if s.ContainerID != "" && s.LocalExportRoot != "" {
		defer func() {
			_ = d.ContainerRemove(ctx, s.ContainerID, container.RemoveOptions{Force: true})
			for _, suffix := range []string{"-config", "-data"} {
				_ = d.VolumeRemove(ctx, s.Volume+suffix, false)
			}
		}()
	}
	require.Empty(t, s.Problem)
	require.Equal(t, localReview, s.Migration)
	require.Equal(t, "Synced", s.SyncState)
	require.Positive(t, s.LastLegacyEvent)
	require.Greater(t, s.CutoverAt, s.LastLegacyEvent)
	require.Zero(t, h.exports.workers.Load())
	require.False(t, h.exports.host.Live())
	require.Empty(t, h.desiredReaders(h.exports))
	wait(len(read()))
	during := read()
	t.Logf("switch duration=%s rows=%d missing=%d", time.Since(started), len(during), verifyHistory(during))
	var preview logexport.RetentionReport
	require.NoError(t, json.Unmarshal(call("retention?environmentId=1", retentionRequest{Action: "preview", Version: c.Version, DestinationID: rule.Definition.DestinationID, ContinuousDays: 1, ManualDays: 1}), &preview))
	require.Zero(t, preview.Removed.Files)
	require.Zero(t, preview.Failed)
	approved := h.manageCollector(ctx, ep, "accept", info.ID)
	require.Equal(t, localManaged, approved.Migration, approved.Problem)
	require.NotEmpty(t, h.manageCollector(ctx, ep, "revert", info.ID).Problem)
	started = time.Now()
	paused := h.manageCollector(ctx, ep, "stop", info.ID)
	require.Empty(t, paused.Problem)
	require.False(t, paused.Running)
	beforeReturn := read()
	count := len(beforeReturn)
	released := h.manageCollector(ctx, ep, "revert", info.ID)
	require.Empty(t, released.Problem)
	wait(count)
	require.True(t, h.exports.host.Live())
	ids := read()
	seen := map[int]bool{}
	for _, n := range ids {
		require.False(t, seen[n], "duplicate event %d", n)
		seen[n] = true
	}
	missing := verifyHistory(ids)
	returning := missing - (beforeReturn[count-1] - beforeReturn[0] + 1 - count)
	t.Logf("stop and revert duration=%s missing=%d total rows=%d total missing=%d duplicates=%d. Export now verified all IDs", time.Since(started), returning, len(ids), missing, len(ids)-len(seen))
}
