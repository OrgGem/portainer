package stacks

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestLogArchiveScopedToMappingAndVersion(t *testing.T) {
	h, db, _, ep := managedFixture(t)
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	host, err := logexport.OpenHost(t.Context(), root, "")
	require.NoError(t, err)
	h.exports = &logRuntime{host: host}
	id, dest, previousID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	field := func(source, name string) logexport.Field {
		return logexport.Field{Source: source, Name: name, Type: "string", Enabled: true}
	}
	previous := logexport.Definition{DestinationID: previousID, Path: "old", Service: "web", Format: logexport.Format{Codec: "CSV", Separator: ";", Fields: []logexport.Field{field("message", "body")}}}
	rule := logexport.Rule{ID: id, Version: 2, SourceID: "stack/1/0", Previous: &previous, Definition: logexport.Definition{
		DestinationID: dest, Path: "current", Service: "api", Format: logexport.Format{Codec: "JSONL", Separator: ",", Fields: []logexport.Field{field("timestamp", "time"), field("container_id", "replica"), field("message", "text")}},
	}}
	cfg := logexport.Config{Version: 14, Rules: []logexport.Rule{rule}, Destinations: []logexport.Destination{{ID: dest, Kind: "Host"}, {ID: previousID, Kind: "Host"}}}
	save := func() { require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, []byte("1"), &cfg)) }
	save()
	put := func(version int, service, file, lines string) {
		v, ok := archiveRule(cfg, rule, version)
		require.True(t, ok)
		dir, err := dailyDirectory(ep, v, service)
		require.NoError(t, err)
		dir = filepath.Join(root, dir, "2024/03/11")
		require.NoError(t, os.MkdirAll(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(lines), 0600))
	}
	first, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	entry := func(id, msg string) string {
		return `{"time":"2024-03-11T11:10:00Z","replica":"` + id + `","text":"` + msg + `"}` + "\n"
	}
	put(1, "web", "11.csv", "previous\n")
	put(2, "api", "11.jsonl", entry(first, "needle")+entry(other, "needle-other"))
	put(2, "api", "11.replay-"+first+".jsonl", entry(first, "needle-replay"))
	put(2, "api", "11.csv", "unrelated\n")
	put(2, "api", "12.jsonl", entry(first, "needle-wrong-bucket"))
	at := time.Date(2024, 3, 11, 11, 0, 0, 0, time.UTC)
	q := archiveRequest{RuleID: id, RuleVersion: 2, Service: "api", ArchiveFilter: logexport.ArchiveFilter{
		From: at, Until: at.Add(time.Hour), Search: "NEEDLE", Limit: 10, ContainerID: first,
	}}
	request := func(q archiveRequest, admin bool, code int) archiveResponse {
		raw, err := json.Marshal(q)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(http.MethodPost, "/stacks/log-mappings/archive?environmentId=1", string(raw), admin))
		require.Equal(t, code, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.NotContains(t, w.Body.String(), root)
		var result archiveResponse
		if code == 200 {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			require.NotNil(t, result.Entries)
		} else {
			require.NotContains(t, w.Body.String(), "needle")
		}
		return result
	}
	request(q, false, 403)
	got := request(q, true, 200)
	require.Len(t, got.Entries, 2)
	require.True(t, got.Fields.ContainerID)
	require.True(t, got.Fields.Time)
	require.Equal(t, 2, got.Files)
	require.Equal(t, 3, got.Scanned)
	for _, e := range got.Entries {
		require.Equal(t, first, e.ContainerID)
	}
	old := q
	old.RuleVersion, old.Service, old.ContainerID, old.Search = 1, "web", "", ""
	got = request(old, true, 200)
	require.False(t, got.Fields.Time)
	require.Len(t, got.Entries, 1)
	require.Equal(t, "previous", got.Entries[0].Line)
	old.ContainerID = first
	request(old, true, 400)
	for _, change := range []func(*archiveRequest){
		func(c *archiveRequest) { c.Service = "../api" },
		func(c *archiveRequest) { c.Service = "other" },
		func(c *archiveRequest) { c.Until = c.From },
		func(c *archiveRequest) { c.Until = c.From.Add(7*24*time.Hour + time.Second) },
		func(c *archiveRequest) { c.Search = strings.Repeat("x", 257) },
		func(c *archiveRequest) { c.ContainerName = "other" },
		func(c *archiveRequest) { c.Limit = 1001 },
		func(c *archiveRequest) { c.Stream = "stdout" },
	} {
		bad := q
		change(&bad)
		request(bad, true, 400)
	}
	missing := q
	missing.RuleVersion = 3
	request(missing, true, 409)
	missing.RuleID = uuid.NewString()
	request(missing, true, 409)
	h.archiveReads = make(chan struct{})
	request(q, true, 429)
	h.archiveReads = make(chan struct{}, 1)
	cfg.Destinations[0].Kind = "S3"
	save()
	request(q, true, 409)
	require.Len(t, archiveVersions(cfg, rule), 1)
	ep.Type = portainer.AgentOnDockerEnvironment
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	old.ContainerID = ""
	request(old, true, 409) // No fallback to the server's Host root on Agent.
	ep.Type = portainer.EdgeAgentOnDockerEnvironment
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	request(old, true, 403)
}
