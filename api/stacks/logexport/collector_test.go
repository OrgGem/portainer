package logexport

import (
	"bytes"
	"os"
	"os/exec"
	"strconv"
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
	for _, kind := range []string{"idle", "host", "loki", "s3", "csv", "regex", "access", "haproxy", "text", "log"} {
		t.Run(kind, func(t *testing.T) {
			r := testCollectorRoute()
			switch kind {
			case "log":
				r.Rule.Definition.Parser = "text"
				r.Rule.Definition.Format.Codec = "LOG"
				r.Rule.Definition.Format.Fields = []Field{{Source: "message", Name: "line", Type: "string", Enabled: true}}
			case "text":
				r.Rule.Definition.Parser = "text"
				r.Rule.Definition.Format.Fields = []Field{
					{Source: "app.status", Name: "status", Type: "integer", Enabled: true},
					{Source: "app.timestamp", Name: "time", Type: "string", Enabled: true},
					{Source: "level", Name: "level", Type: "string", Enabled: true},
					{Source: "app.client_ip", Name: "ip", Type: "string", Enabled: true},
					{Source: "app.trace_id", Name: "trace", Type: "string", Enabled: true},
					{Source: "app.note", Name: "note", Type: "string", Enabled: true},
					{Source: "app.message", Name: "detail", Type: "string", Enabled: true},
					{Source: "message", Name: "line", Type: "string", Enabled: true},
				}
			case "regex":
				r.Rule.Definition.Filter.Conditions = []Condition{{"app.user", "regex", "^app_a$"}, {"app.query_string", "contains", "SELECT"}}
			case "access", "haproxy":
				r.Rule.Definition.Parser = "access"
				if kind == "haproxy" {
					r.Rule.Definition.Parser = "json"
				}
				r.Rule.Definition.Filter.Conditions = []Condition{{"app.client_ip", "regex", `^203[.]0[.]113[.]8$`}}
				r.Rule.Definition.Format.Fields = []Field{
					{Source: "app.client_ip", Name: "client_ip", Type: "string", Enabled: true},
					{Source: "app.status", Name: "status", Type: "integer", Enabled: true},
					{Source: "app.path", Name: "path", Type: "string", Enabled: true},
				}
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
			require.NotContains(t, string(out), "E620")
			if kind == "idle" {
				return
			}
			program, err := r.program()
			require.NoError(t, err)
			body, err := json.Marshal(map[string]any{
				"sources":    map[string]any{"input": map[string]any{"type": "stdin", "decoding": map[string]string{"codec": "json"}}},
				"transforms": map[string]any{"check": map[string]any{"type": "remap", "inputs": []string{"input"}, "source": program, "drop_on_error": true, "drop_on_abort": true}},
				"sinks":      map[string]any{"out": map[string]any{"type": "console", "inputs": []string{"check"}, "encoding": map[string]string{"codec": "text"}}},
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(file, body, 0600))
			cmd := exec.Command(bin, "--config", file, "--threads", "1")
			// Run the actual transform and keep compiler diagnostics separate from events.
			var diagnostics bytes.Buffer
			cmd.Stderr = &diagnostics
			cmd.Env = []string{"VECTOR_LOG=warn"}
			var input strings.Builder
			for _, user := range []string{"app_a", "app_b", "wrong_container", "malformed"} {
				id := r.Meta.ContainerID
				if user == "wrong_container" {
					id = "wrong"
					user = "app_a"
				}
				msg := `{"user":"` + user + `","timestamp":"2026-12-03 12:20:20.233 UTC","error_severity":"LOG","private":"omit","message":"duration: 0.4 ms  statement: SELECT 1"}`
				if kind == "haproxy" {
					msg = `{"client_ip":"203.0.113.8","method":"GET","path":"/orders","status":200,"bytes":642,"duration_ms":12,"target":"7/111/web","backend":"be_1"}`
					if user == "app_b" {
						msg = strings.Replace(msg, "203.0.113.8", "203.0.113.10", 1)
					}
				}
				if kind == "access" {
					msg = accessExample
					if user == "app_b" {
						msg = strings.Replace(msg, "203.0.113.8", "203.0.113.10", 1)
					}
				}
				if kind == "log" {
					msg = `"@billing, user=` + user + ` says "hello, 世界" token=omit"`
				}
				if kind == "text" {
					msg = strings.Replace(textExample, "app_a", user, 1)
				}
				if user == "malformed" {
					msg = "{"
				}
				require.NoError(t, json.NewEncoder(&input).Encode(map[string]any{"container_id": id, "stream": "stderr", "message": msg}))
			}
			cmd.Stdin = strings.NewReader(input.String())
			out, err = cmd.Output()
			require.NoError(t, err, diagnostics.String())
			require.NotContains(t, diagnostics.String(), "E620")
			require.Equal(t, 1, strings.Count(string(out), "\n"), string(out))
			if kind == "log" {
				require.Equal(t, `@billing, user=app_a says "hello, 世界" token=[REDACTED]`+"\n", string(out))
				return
			}
			if kind == "text" {
				d := r.Rule.Definition
				d.Filter = nil
				want, err := d.Encode(Event{Message: textExample})
				require.NoError(t, err)
				require.JSONEq(t, string(want), string(out))
				return
			}
			if kind == "access" || kind == "haproxy" {
				require.JSONEq(t, `{"client_ip":"203.0.113.8","status":200,"path":"/orders"}`, string(out))
				return
			}
			require.Contains(t, string(out), "app_a")
			require.Contains(t, string(out), "SELECT 1")
			require.Contains(t, string(out), "success")
			require.Contains(t, string(out), "2026-12-03T12:20:20.233Z")
			require.NotContains(t, string(out), "omit")
		})
	}
}

// Run the generated file sink with deterministic Docker event timestamps.
// The late event belongs in the old file, even after crossing midnight.
func TestVectorCollectorUTCRotation(t *testing.T) {
	bin := os.Getenv("TEST_VECTOR_BINARY")
	if bin == "" {
		t.Skip("set TEST_VECTOR_BINARY to Vector 0.63")
	}
	route := testCollectorRoute()
	cfg, err := CollectorConfig([]CollectorRoute{route})
	require.NoError(t, err)
	var graph map[string]any
	require.NoError(t, json.Unmarshal(cfg, &graph))
	root := t.TempDir()
	graph["data_dir"] = root
	graph["sources"] = map[string]any{"docker": map[string]any{"type": "stdin", "decoding": map[string]string{"codec": "json"}}}
	for _, raw := range graph["transforms"].(map[string]any) {
		transform := raw.(map[string]any)
		transform["source"] = ".timestamp = parse_timestamp!(.at, format: \"%+\")\n" + transform["source"].(string)
	}
	for _, raw := range graph["sinks"].(map[string]any) {
		sink := raw.(map[string]any)
		sink["path"] = strings.Replace(sink["path"].(string), "/exports/", root+"/", 1)
		sink["base_dir"] = root
	}
	file := root + "/vector.json"
	data, err := json.Marshal(graph)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, data, 0600))
	var input strings.Builder
	for i, at := range []string{"2026-12-31T23:59:59.999999999Z", "2027-01-01T07:00:00+07:00", "2026-12-31T23:59:59Z"} {
		line := `{"timestamp":"2026-12-03 12:20:20.233 UTC","error_severity":"LOG","user":"app_a","message":"duration: 0.4 ms  statement: SELECT ` + strconv.Itoa(i) + `"}`
		require.NoError(t, json.NewEncoder(&input).Encode(map[string]string{"container_id": route.Meta.ContainerID, "at": at, "message": line, "stream": "stdout"}))
	}
	cmd := exec.Command(bin, "--config", file, "--threads", "1")
	cmd.Env = []string{"VECTOR_LOG=error", "TZ=Asia/Bangkok"}
	cmd.Stdin = strings.NewReader(input.String())
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	for name, expected := range map[string][]string{"2026/12/31/23": {"SELECT 0", "SELECT 2"}, "2027/01/01/00": {"SELECT 1"}} {
		rows, err := os.ReadFile(root + "/" + route.Directory + "/" + name + ".jsonl")
		require.NoError(t, err)
		var got []string
		for line := range strings.Lines(string(rows)) {
			var row map[string]string
			require.NoError(t, json.Unmarshal([]byte(line), &row))
			got = append(got, row["query"])
		}
		require.ElementsMatch(t, expected, got)
	}
}

func TestRenderCollectorInputNormalizesCRLF(t *testing.T) {
	crlf := strings.ReplaceAll(collectorInput, "\n", "\r\n")
	require.Contains(t, crlf, "__TEXT_FIELDS__\r\n")

	renderedEmpty := renderCollectorInput(crlf, accessPattern, "")
	require.NotContains(t, renderedEmpty, "__TEXT_FIELDS__")
	require.NotContains(t, renderedEmpty, "__ACCESS_PATTERN__")
	require.NotContains(t, renderedEmpty, "\r")

	renderedText := renderCollectorInput(crlf, accessPattern, "app = {}\n")
	require.NotContains(t, renderedText, "__TEXT_FIELDS__")
	require.Contains(t, renderedText, "app = {}\n")
	require.NotContains(t, renderedText, "\r")
}
