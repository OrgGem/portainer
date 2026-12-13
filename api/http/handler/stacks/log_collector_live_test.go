package stacks

import (
	"bytes"
	"fmt"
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
	"github.com/stretchr/testify/require"
)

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
	source := run(t, "run", "--pull=never", "--network=none", "-d", "alpine:latest", "sleep", "300")
	t.Cleanup(func() { run(t, "rm", "-f", source) })
	for _, mode := range []string{"local", "agent"} {
		t.Run(mode, func(t *testing.T) {
			h, db, _, ep := managedFixture(t)
			t.Setenv("PORTAINER_VECTOR_HOT_RELOAD", "1")
			t.Setenv("PORTAINER_LOG_EXPORT_ROOT", "")
			t.Setenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT", "")
			ss := crypto.NewECDSAService("")
			_, _, err := ss.GenerateKeyPair()
			require.NoError(t, err)
			h.DockerClientFactory = dc.NewClientFactory(ss, nil)
			if mode == "agent" {
				id := run(t, "run", "--pull=never", "-d", "-p", "127.0.0.1::9001", "-v", "/var/run/docker.sock:/var/run/docker.sock:ro", "portainer/agent:2.45.3")
				t.Cleanup(func() { run(t, "rm", "-f", id) })
				ep.Type = portainer.AgentOnDockerEnvironment
				ep.URL = "tcp://" + run(t, "port", id, "9001/tcp")
				ep.TLSConfig.TLS, ep.TLSConfig.TLSSkipVerify = true, true
				require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
				time.Sleep(2 * time.Second)
			}
			host := run(t, "info", "--format", "{{.ID}}")
			ctx := t.Context()
			s := h.manageCollector(ctx, ep, "install", host)
			if s.ContainerID != "" && strings.HasPrefix(s.Volume, "portainer-vector-") {
				id, vol := s.ContainerID, s.Volume
				t.Cleanup(func() {
					run(t, "rm", "-f", id)
					run(t, "volume", "rm", vol, vol+"-config", vol+"-data")
				})
			}
			require.Empty(t, s.Problem)
			require.Equal(t, "Synced", s.SyncState)
			require.True(t, s.HotReload)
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
				c, err = h.commitLogChange(ctx, ep, logDetails{Global: true, logEnvironment: logEnvironment{ID: ep.ID, Managed: true, Agent: mode == "agent"}}, logexport.Change{Action: action, Version: c.Version, SourceID: rule.SourceID, ID: rule.ID, Actor: u.ID}, logSource{})
				require.NoError(t, err)
				before := s
				prev := s.ReloadCount
				s = h.manageCollector(ctx, ep, "reconcile", "")
				require.Empty(t, s.Problem)
				require.Equal(t, "Synced", s.SyncState)
				require.Equal(t, s.DesiredRevision, s.AppliedRevision)
				require.Greater(t, s.ReloadCount, prev)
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
				}
				t.Logf("revision=%d reloads=%d pid=%s expected=%q", s.AppliedRevision, s.ReloadCount, pid, who)
			}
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
		})
	}
}
