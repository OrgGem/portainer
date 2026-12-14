package stacks

import (
	"bytes"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/crypto"
	dc "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

// Exercise the Edge branch of ClientFactory using an isolated Agent as the
// far side. The control-plane check-in and Chisel transport are separate.
type labEdgeTunnel struct {
	portainer.ReverseTunnelService
	endpoint *portainer.Endpoint
}

func (s *labEdgeTunnel) TunnelAddr(ep *portainer.Endpoint) (string, error) {
	if ep.EdgeID != "lab" || ep.ID != s.endpoint.ID {
		return "", fmt.Errorf("unexpected Edge environment")
	}
	return strings.TrimPrefix(s.endpoint.URL, "tcp://"), nil
}

// Run on a disposable Linux Docker daemon with the pinned image preloaded.
// Use a fresh Agent on the same daemon for the second transport.
func TestCollectorLive(t *testing.T) {
	if os.Getenv("TEST_VECTOR_DOCKER") != "1" {
		t.Skip("requires an isolated Docker daemon")
	}
	fips.InitFIPS(false)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		result, err := exec.Command("docker", args...).CombinedOutput()
		require.NoError(t, err, string(result))
		return strings.TrimSpace(string(result))
	}
	source := run(t, "run", "--pull=never", "--network=none", "--log-driver=json-file", "--log-opt=max-size=10k", "-d", "alpine:latest", "sleep", "600")
	t.Cleanup(func() { run(t, "rm", "-f", source) })
	for _, mode := range []string{"local", "agent", "edge"} {
		t.Run(mode, func(t *testing.T) {
			h, db, _, ep := managedFixture(t)
			t.Setenv("PORTAINER_VECTOR_HOT_RELOAD", "1")
			t.Setenv("PORTAINER_LOG_EXPORT_ROOT", "")
			t.Setenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT", "")
			ss := crypto.NewECDSAService("")
			_, _, err := ss.GenerateKeyPair()
			require.NoError(t, err)
			var tunnel portainer.ReverseTunnelService
			if mode == "edge" {
				t.Setenv("PORTAINER_VECTOR_EDGE", "1")
				tunnel = &labEdgeTunnel{endpoint: ep}
			}
			h.DockerClientFactory = dc.NewClientFactory(ss, tunnel)
			reopen := func() *Handler {
				t.Helper()
				require.NoError(t, db.Close())
				created, err := db.Open()
				require.NoError(t, err)
				require.False(t, created)
				saved, err := db.Endpoint().Endpoint(ep.ID)
				require.NoError(t, err)
				require.Equal(t, ep.URL, saved.URL)
				return &Handler{DataStore: db, DockerClientFactory: dc.NewClientFactory(ss, tunnel)}
			}
			var agentID string
			if mode != "local" {
				// Docker may change an ephemeral mapping on restart. Keep
				// the endpoint immutable, as required by the registration.
				listener, err := net.Listen("tcp4", "127.0.0.1:0")
				require.NoError(t, err)
				bind := listener.Addr().String()
				require.NoError(t, listener.Close())
				id := run(t, "run", "--pull=never", "-d", "-p", bind+":9001", "-v", "/var/run/docker.sock:/var/run/docker.sock:ro", "portainer/agent:2.45.3")
				agentID = id
				t.Cleanup(func() { run(t, "rm", "-f", id) })
				ep.Type = portainer.AgentOnDockerEnvironment
				if mode == "edge" {
					ep.Type = portainer.EdgeAgentOnDockerEnvironment
					ep.EdgeID = "lab"
				}
				ep.URL = "tcp://" + run(t, "port", id, "9001/tcp")
				ep.TLSConfig.TLS, ep.TLSConfig.TLSSkipVerify = true, true
				require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
				time.Sleep(2 * time.Second)
			}
			host := run(t, "info", "--format", "{{.ID}}")
			ctx := t.Context()
			s := h.manageCollector(ctx, ep, "install", host)
			if s.ContainerID != "" && strings.HasPrefix(s.Volume, "portainer-vector-") {
				vol := s.Volume
				t.Cleanup(func() {
					// Version changes replace the ID but retain the same private volume.
					for id := range strings.FieldsSeq(run(t, "ps", "-aq", "--filter", "volume="+vol, "--filter", "label="+collectorLabel)) {
						run(t, "rm", "-f", id)
					}
					run(t, "volume", "rm", vol, vol+"-config", vol+"-data")
				})
			}
			require.Empty(t, s.Problem)
			require.Equal(t, "Synced", s.SyncState)
			require.True(t, s.HotReload)
			if os.Getenv("TEST_VECTOR_IMAGES") == "1" {
				for _, action := range []string{"downgrade", "upgrade"} {
					previous := s
					require.NotEmpty(t, h.manageCollectorForID(ctx, ep, action, host, s.ContainerID).Problem)
					s = h.manageCollector(ctx, ep, "stop", host)
					require.Empty(t, s.Problem)
					require.NotEmpty(t, h.manageCollectorForID(ctx, ep, action, host, "stale").Problem)
					s = h.manageCollectorForID(ctx, ep, action, host, s.ContainerID)
					require.Empty(t, s.Problem)
					require.Nil(t, s.ImageChange)
					require.NotEqual(t, previous.ContainerID, s.ContainerID)
					require.Equal(t, previous.Volume, s.Volume)
					require.Equal(t, "Paused", s.SyncState)
					require.Equal(t, previous.AppliedRevision+1, s.AppliedRevision)
					require.NotEqual(t, previous.FileSHA, s.FileSHA)
					require.Equal(t, "false", run(t, "inspect", "-f", "{{.State.Running}}", s.ContainerID))
					want := collectorImage
					if action == "downgrade" {
						want = previousImage
					}
					require.Equal(t, want, run(t, "inspect", "-f", "{{.Config.Image}}", s.ContainerID))
					s = h.manageCollector(ctx, ep, "start", host)
					require.Empty(t, s.Problem)
					require.Equal(t, "Synced", s.SyncState)
					require.Contains(t, run(t, "exec", s.ContainerID, "vector", "--version"), imageVersion(want))
					t.Logf("%s verified %s, revision %d, unchanged volume", action, imageVersion(want), s.AppliedRevision)
				}
			}
			pid := run(t, "inspect", "-f", "{{.State.Pid}} {{.State.StartedAt}} {{.RestartCount}}", s.ContainerID)
			u := &portainer.User{Username: "review", Role: portainer.AdministratorRole}
			require.NoError(t, db.User().Create(u))
			rule := logexport.Rule{ID: "6ba7b810-9dad-41d1-80b4-00c04fd430c8", SourceID: "container/" + source, Version: 1, Definition: logexport.Definition{
				DestinationID: "12345678-1234-4321-8432-000000000000", Path: "queries", Stream: "both", Parser: "postgres", TemplateID: "postgres",
				Filter: &logexport.Filter{Mode: "AND", Conditions: []logexport.Condition{{Source: "app.user", Operator: "regex", Value: "^app_a$"}}},
				Format: logexport.Format{Codec: "JSONL", Separator: ",", Fields: []logexport.Field{
					{Source: "app.user", Name: "user", Type: "string", Enabled: true},
					{Source: "app.query_string", Name: "query_string", Type: "string", Enabled: true},
					{Source: "app.datetime", Name: "datetime", Type: "timestamp", Enabled: true},
					{Source: "app.event_action", Name: "event_action", Type: "string", Enabled: true},
					{Source: "app.status", Name: "status", Type: "string", Enabled: true},
				}},
			}}
			c := logexport.Config{Rules: []logexport.Rule{rule}, Destinations: []logexport.Destination{{ID: rule.Definition.DestinationID, Name: "test", Kind: "Host"}}}
			require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, []byte("1"), &c))
			d, err := h.DockerClientFactory.CreateClient(ep, "", nil)
			require.NoError(t, err)
			defer func() { _ = d.Close() }()
			rule.Definition.Filter.Conditions[0].Value = `\Qapp_a\E`
			require.ErrorIs(t, writeCollectorConfig(ctx, d, s.Volume, nil, []logexport.Rule{rule}), logexport.ErrInvalid)
			rule.Definition.Filter.Conditions[0].Value = "^app_a$"
			run(t, "exec", s.ContainerID, "sh", "-ec", `head -c 70000 /dev/zero >> /var/lib/vector/portainer-ack`)
			for step, who := range []string{"app_a", "", "app_b", ""} {
				action := "start"
				if who == "" {
					action = "stop"
				}
				if step == 2 {
					rule.Definition.Filter.Conditions[0].Value = "^app_b$"
					c, err = logexport.Update(db, ep.ID, logexport.Change{Action: "save", SourceID: rule.SourceID, ID: rule.ID, Version: c.Version, Definition: rule.Definition}, "test", nil, true)
					require.NoError(t, err)
				}
				var change logexport.ChangeResult
				before := s
				prev := s.ReloadCount
				if agentID != "" && step == 3 {
					// Stop only the disposable transport. Vector must keep
					// serving the previous graph until it can acknowledge stop.
					run(t, "stop", "-t", "3", agentID)
					w := httptest.NewRecorder()
					payload := fmt.Sprintf(`{"Version":%d,"Action":"stop","SourceID":%q,"ID":%q}`, c.Version, rule.SourceID, rule.ID)
					h.ServeHTTP(w, operatorRequest("PUT", "/stacks/log-mappings?environmentId=1&track=true", payload, true))
					require.Equal(t, 202, w.Code, w.Body.String())
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &change))
					require.NotNil(t, change.Operation)
					cold := reopen()
					offline := cold.manageCollector(ctx, ep, "status", "")
					require.True(t, offline.PendingStop)
					require.True(t, offline.Offline)
					require.NotEmpty(t, offline.Problem)
					require.Equal(t, change.Operation, offline.Request)
					// The retained request does not stop the disconnected
					// collector. Confirm the old rule is actually still live.
					run(t, "exec", source, "sh", "-c", `echo "$1" > /proc/1/fd/1`, "sh", `{"user":"app_b","timestamp":"2026-12-03 12:20:20.233 UTC","error_severity":"LOG","message":"duration: 0.4 ms  statement: SELECT 9999"}`)
					time.Sleep(2 * time.Second)
					buffered := run(t, "exec", s.ContainerID, "find", "/exports", "-name", "*.jsonl", "-exec", "cat", "{}", ";")
					require.Equal(t, 1, strings.Count(buffered, "SELECT 9999"))
					require.Equal(t, before.AppliedRevision, offline.AppliedRevision)
					require.Equal(t, pid, run(t, "inspect", "-f", "{{.State.Pid}} {{.State.StartedAt}} {{.RestartCount}}", s.ContainerID))
					run(t, "start", agentID)
					require.Equal(t, ep.URL, "tcp://"+run(t, "port", agentID, "9001/tcp"))
					time.Sleep(2 * time.Second)
					s = cold.manageCollector(ctx, ep, "reconcile", "")
					require.False(t, s.PendingStop)
					t.Logf("offline stop accepted as 202, restored request at revision %d", change.Operation.Revision)
				} else {
					change, err = h.commitLogChange(ctx, ep, logDetails{Global: true, logEnvironment: logEnvironment{ID: ep.ID, Managed: true, Agent: mode != "local"}}, logexport.Change{Action: action, Version: c.Version, SourceID: rule.SourceID, ID: rule.ID, Actor: u.ID}, logSource{})
					require.NoError(t, err)
					s = h.manageCollector(ctx, ep, "reconcile", "")
				}
				c = change.Config
				require.NotNil(t, change.Operation)
				require.Empty(t, s.Problem)
				require.Equal(t, "Synced", s.SyncState)
				require.Equal(t, s.DesiredRevision, s.AppliedRevision)
				require.Greater(t, s.ReloadCount, prev)
				require.True(t, routingConfirmed(s, *change.Operation, action))
				if step == 0 {
					require.ErrorIs(t, writeCollectorConfig(ctx, d, s.Volume, []byte(`{"sources":`), nil), logexport.ErrInvalid)
					require.Equal(t, s.FileSHA, digestOf([]byte(run(t, "exec", s.ContainerID, "cat", "/config/managed.json"))))
					same := h.manageCollector(ctx, ep, "reconcile", "")
					require.Empty(t, same.Problem)
					require.Equal(t, s.OperationID, same.OperationID)
					require.Equal(t, s.ReloadCount, same.ReloadCount)
					run(t, "exec", s.ContainerID, "sh", "-ec", `test "$(wc -c < /var/lib/vector/portainer-ack)" -lt 65536`)
					// A global data_dir change passes validation but Vector
					// rejects it during hot reload. Prove the old App A rule
					// remains usable after the rollback, with a new ACK.
					fresh := func() ([]logexport.CollectorRoute, error) { return h.collectorRoutes(ctx, d, ep, c) }
					routes, err := fresh()
					require.NoError(t, err)
					config, err := logexport.CollectorConfig(routes)
					require.NoError(t, err)
					require.Equal(t, s.Digest, digestOf(config))
					rejected := bytes.Replace(config, []byte(`"data_dir":"/var/lib/vector"`), []byte(`"data_dir":"/var/lib/vector/other"`), 1)
					require.NotEqual(t, s.Digest, digestOf(rejected))
					save := func(next collectorRegistration) error {
						return db.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &next)
					}
					target := &dockerApply{d: d, ep: ep.ID, reg: s.collectorRegistration}
					defer target.close()

					pending := applyRevision(ctx, target, s, rejected, routes, save)
					require.Equal(t, rollbackPending, pending.SyncState, pending.Problem)
					require.Contains(t, run(t, "logs", "--tail", "20", s.ContainerID), "global_options_changed")
					restored := restoreCollector(ctx, target, pending, save, fresh)
					target.close()
					target.cleanup = nil
					require.Equal(t, rolledBack, restored.SyncState, restored.Problem)
					require.Equal(t, s.AppliedRevision, restored.AppliedRevision)
					require.Greater(t, restored.DesiredRevision, restored.AppliedRevision)
					require.NotEqual(t, pending.OperationID, restored.OperationID)
					require.Greater(t, restored.ReloadCount, s.ReloadCount)
					require.Equal(t, restored.FileSHA, digestOf([]byte(run(t, "exec", s.ContainerID, "cat", "/config/managed.json"))))
					t.Logf("rollback confirmed at revision=%d requested=%d", restored.AppliedRevision, restored.DesiredRevision)
					s = restored

				}
				require.Equal(t, pid, run(t, "inspect", "-f", "{{.State.Pid}} {{.State.StartedAt}} {{.RestartCount}}", s.ContainerID))
				for _, user := range []string{"app_a", "app_b"} {
					line := fmt.Sprintf(`{"user":"%s","timestamp":"2026-12-03 12:20:20.233 UTC","error_severity":"LOG","message":"duration: 0.4 ms  statement: SELECT %d"}`, user, step)
					run(t, "exec", source, "sh", "-c", `echo "$1" > /proc/1/fd/1`, "sh", line)
				}
				time.Sleep(2 * time.Second)
				lines := run(t, "exec", s.ContainerID, "find", "/exports", "-name", "*.jsonl", "-exec", "cat", "{}", ";")
				query := fmt.Sprintf("SELECT %d", step)
				if who == "" {
					require.NotContains(t, lines, query)
				} else {
					require.Equal(t, 1, strings.Count(lines, query), lines)
					for row := range strings.Lines(lines) {
						if strings.Contains(row, query) {
							require.Contains(t, row, who)
						}
					}
				}
				if step == 2 {
					// Reproduce a crash after Vector accepted B but before
					// the final DB commit, leaving the last confirmed state idle.
					interrupted := s.collectorRegistration
					interrupted.SyncState = "Verifying"
					interrupted.AppliedRevision, interrupted.Digest = before.AppliedRevision, before.Digest
					interrupted.PendingRoutes, interrupted.ActiveRoutes = s.ActiveRoutes, before.ActiveRoutes
					interrupted.Applied, interrupted.Readers = before.Applied, before.Readers
					interrupted.ReloadCount, interrupted.FileSHA = before.ReloadCount, before.FileSHA
					require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &interrupted))
					cold := reopen()
					recovered := cold.manageCollector(ctx, ep, "reconcile", "")
					require.Empty(t, recovered.Problem)
					require.Equal(t, s.OperationID, recovered.OperationID)
					require.Equal(t, s.ReloadCount, recovered.ReloadCount)
					require.True(t, routingConfirmed(recovered, *change.Operation, action))
					t.Log("reopened BoltDB and recovered verified ACK without a second reload")
				}
				t.Logf("revision=%d reloads=%d pid=%s expected=%q", s.AppliedRevision, s.ReloadCount, pid, who)
			}
			run(t, "restart", s.ContainerID)
			restartedState := h.manageCollector(ctx, ep, "status", "")
			require.NotEqual(t, "Synced", restartedState.SyncState)
			verified := h.manageCollector(ctx, ep, "reconcile", "")
			require.Empty(t, verified.Problem)
			require.Equal(t, "Synced", verified.SyncState)
			require.NotEqual(t, s.StartedAt, verified.StartedAt)
			t.Log("new process verified after Docker restart")
			stopped := h.manageCollector(ctx, ep, "stop", host)
			require.Empty(t, stopped.Problem)
			require.False(t, stopped.Running)
			require.True(t, stopped.Paused)
			restarted := &Handler{DataStore: db, DockerClientFactory: h.DockerClientFactory}
			paused := restarted.manageCollector(ctx, ep, "reconcile", "")
			require.False(t, paused.Running)
			require.True(t, paused.Paused)
			require.Empty(t, paused.Problem)
			resumed := restarted.manageCollector(ctx, ep, "start", host)
			require.Empty(t, resumed.Problem)
			require.Equal(t, "Synced", resumed.SyncState)
			require.NotEqual(t, s.StartedAt, resumed.StartedAt)
			require.Zero(t, resumed.ReloadCount)
			require.False(t, resumed.Paused)

			// Activate A again with a busy source, then revoke the approving
			// user's role. No traffic after the verified revocation may escape.
			rule.Definition.Filter.Conditions[0].Value = "^app_a$"
			c, err = logexport.Update(db, ep.ID, logexport.Change{Action: "save", SourceID: rule.SourceID, ID: rule.ID, Version: c.Version, Definition: rule.Definition}, "test", nil, true)
			require.NoError(t, err)
			line := func(user, marker string) string {
				return fmt.Sprintf(`{"user":"%s","timestamp":"2026-12-03 12:20:20.233 UTC","error_severity":"LOG","message":"duration: 0.4 ms  statement: SELECT %s"}`, user, marker)
			}
			run(t, "exec", "-d", source, "sh", "-c", `i=0; while [ $i -lt 200 ]; do echo "$1" >/proc/1/fd/1; echo "$2" >/proc/1/fd/1; i=$((i+1)); sleep 0.1; done`, "sh", line("app_a", "busy_a"), line("app_b", "busy_b"))
			c, err = logexport.Update(db, ep.ID, logexport.Change{Action: "start", SourceID: rule.SourceID, ID: rule.ID, Version: c.Version, Actor: u.ID}, "test", nil, true)
			require.NoError(t, err)
			active := restarted.manageCollector(ctx, ep, "reconcile", "")
			require.Empty(t, active.Problem)
			require.Equal(t, 1, active.Readers[rule.ID])
			require.EqualValues(t, 10*1024, active.JSONFileSegments[rule.ID])
			read := func() string {
				return run(t, "exec", s.ContainerID, "find", "/exports", "-name", "*.jsonl", "-exec", "cat", "{}", ";")
			}
			for deadline := time.Now().Add(6 * time.Second); !strings.Contains(read(), "busy_a"); {
				require.True(t, time.Now().Before(deadline), "waiting for busy source")
				time.Sleep(500 * time.Millisecond)
			}
			require.False(t, restarted.approvalRevoked(c))
			u.Role = portainer.StandardUserRole
			require.NoError(t, db.User().Update(u.ID, u))
			require.True(t, restarted.approvalRevoked(c))
			revoked := restarted.manageCollector(ctx, ep, "reconcile", "")
			require.Equal(t, "Synced", revoked.SyncState, revoked.Problem)
			require.Empty(t, revoked.Readers)
			require.Equal(t, resumed.StartedAt, revoked.StartedAt)
			require.Greater(t, revoked.ReloadCount, active.ReloadCount)
			run(t, "exec", source, "sh", "-c", `echo "$1" >/proc/1/fd/1`, "sh", line("app_a", "after_revoke"))
			time.Sleep(2 * time.Second)
			rows := read()
			require.NotContains(t, rows, "busy_b")
			require.NotContains(t, rows, "after_revoke")
			cold := reopen().manageCollector(ctx, ep, "reconcile", "")
			require.Empty(t, cold.Problem)
			require.Empty(t, cold.Readers)
			t.Log("revoked administrator, removed active reader under load without restart")
		})
	}
}
