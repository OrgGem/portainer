package logexport

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func testCollectorRoute() CollectorRoute {
	return CollectorRoute{
		EnvironmentID: 2, StackID: 3, Directory: "stack-3/queries/db/rule-a/v1",
		Meta: Event{ContainerID: strings.Repeat("a", 64), Stack: "pg", Service: "db", ContainerName: "pg-db-1", Environment: "test"},
		Rule: Rule{ID: "6ba7b810-9dad-41d1-80b4-00c04fd430c8", EnabledBy: 1, EnabledAt: 1, Definition: Definition{
			DestinationID: "12345678-1234-4321-8432-000000000000", Stream: "both", Parser: "postgres",
			Filter: &Filter{Mode: "AND", Conditions: []Condition{{Source: "app.user", Operator: "equals", Value: "app_a"}}},
			Format: Format{Codec: "JSONL", Separator: ",", Fields: []Field{
				{Source: "app.user", Name: "user", Type: "string", Enabled: true},
				{Source: "app.query_string", Name: "query", Type: "string", Enabled: true},
				{Source: "app.status", Name: "status", Type: "string", Enabled: true},
				{Source: "app.datetime", Name: "datetime", Type: "timestamp", Enabled: true},
				{Source: "app.event_action", Name: "action", Type: "string", Enabled: true},
			}},
		}},
	}
}
func TestCollectorConfig(t *testing.T) {
	cfg, err := CollectorConfig(nil)
	require.NoError(t, err)
	require.NotContains(t, string(cfg), "docker_logs")
	a, b := testCollectorRoute(), testCollectorRoute()
	b.Meta.ContainerID = strings.Repeat("b", 64)
	b.Rule.Definition.Filter.Conditions[0].Value = `"} abort ${INJECT}`
	cfg, err = CollectorConfig([]CollectorRoute{a, b})
	require.NoError(t, err)
	require.NotContains(t, string(cfg), "INJECT")
	rev, err := CollectorConfig([]CollectorRoute{b, a})
	require.NoError(t, err)
	require.Equal(t, string(cfg), string(rev))
	b.Directory = "../escape"
	_, err = CollectorConfig([]CollectorRoute{b})
	require.Error(t, err)
	a.Loki = &LokiTarget{Endpoint: "https://example.org", EnvironmentID: 2, TokenFile: "/private/token"}
	_, err = CollectorConfig([]CollectorRoute{a})
	require.Error(t, err)
	a.Loki.TokenFile = ""
	a.Loki.EnvironmentID = 1
	_, err = CollectorConfig([]CollectorRoute{a})
	require.Error(t, err)
}
func TestVectorCollector(t *testing.T) {
	bin := os.Getenv("TEST_VECTOR_BINARY")
	if bin == "" {
		t.Skip("set TEST_VECTOR_BINARY to Vector 0.63")
	}
	for _, kind := range []string{"idle", "host", "loki", "s3", "csv"} {
		t.Run(kind, func(t *testing.T) {
			r := testCollectorRoute()
			switch kind {
			case "loki":
				r.Loki = &LokiTarget{Endpoint: "https://example.org", EnvironmentID: 2, Tenant: "tenant"}
			case "s3":
				r.S3 = &S3Target{Bucket: "test-bucket", Region: "us-east-1", Prefix: "test", EnvironmentID: 2}
			case "csv":
				r.Rule.Definition.Format.Codec = "CSV"
			}
			routes := []CollectorRoute{r}
			if kind == "idle" {
				routes = nil
			}
			cfg, err := CollectorConfig(routes)
			require.NoError(t, err)
			file := t.TempDir() + "/test.json"
			require.NoError(t, os.WriteFile(file, cfg, 0600))
			out, err := exec.Command(bin, "validate", "--no-environment", file).CombinedOutput()
			require.NoError(t, err, string(out))
			if kind == "idle" {
				return
			}
			program, err := r.program()
			require.NoError(t, err)
			body, err := json.Marshal(map[string]any{
				"sources":    map[string]any{"input": map[string]any{"type": "stdin", "decoding": map[string]string{"codec": "json"}}},
				"transforms": map[string]any{"check": map[string]any{"type": "remap", "inputs": []string{"input"}, "source": ".timestamp = now()\n" + program, "drop_on_error": true, "drop_on_abort": true}},
				"sinks":      map[string]any{"out": map[string]any{"type": "console", "inputs": []string{"check"}, "encoding": map[string]string{"codec": "text"}}},
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(file, body, 0600))
			cmd := exec.Command(bin, "--config", file, "--threads", "1")
			cmd.Env = []string{"VECTOR_LOG=error"}
			var input strings.Builder
			for _, user := range []string{"app_a", "app_b", "wrong_container", "malformed"} {
				id := r.Meta.ContainerID
				if user == "wrong_container" {
					id = "wrong"
					user = "app_a"
				}
				msg := `{"user":"` + user + `","timestamp":"2026-12-03 12:20:20.233 UTC","error_severity":"LOG","private":"omit","message":"duration: 0.4 ms  statement: SELECT 1"}`
				if user == "malformed" {
					msg = "{"
				}
				require.NoError(t, json.NewEncoder(&input).Encode(map[string]any{"container_id": id, "stream": "stderr", "message": msg}))
			}
			cmd.Stdin = strings.NewReader(input.String())
			out, err = cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			require.Equal(t, 1, strings.Count(string(out), "\n"), string(out))
			require.Contains(t, string(out), "app_a")
			require.Contains(t, string(out), "SELECT 1")
			require.Contains(t, string(out), "success")
			require.Contains(t, string(out), "2026-12-03T12:20:20.233Z")
			require.NotContains(t, string(out), "omit")
		})
	}
}
