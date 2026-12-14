package logexport

import (
	"bytes"
	"encoding/csv"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func TestCollectorMountRoundTrip(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	host, err := OpenHost(t.Context(), root, "")
	require.NoError(t, err)
	probe := func(name, nonce string) error {
		return os.WriteFile(filesystem.JoinPaths(root, name), []byte(nonce), 0600)
	}
	for _, invalid := range []string{"", "/", "../outside", "/host/../logs"} {
		require.ErrorIs(t, host.VerifyBind(invalid, probe), ErrStorage)
	}
	require.ErrorIs(t, host.VerifyBind("/host", func(string, string) error { return nil }), ErrStorage)
	require.NoError(t, host.VerifyBind("/host", probe))
	files, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, files)
}

// Exercise the actual embedded VRL and compare parsed rows, since Vector
// quotes all delimited cells whereas encoding/csv quotes only when needed.
func TestCollectorLocalParity(t *testing.T) {
	checkLocalParity(t, false)
}

func TestReviewNumericFilterParity(t *testing.T) {
	checkLocalParity(t, true)
}

func checkLocalParity(t *testing.T, numeric bool) {
	t.Helper()
	binary := os.Getenv("TEST_VECTOR_BINARY")
	if binary == "" {
		t.Skip("set TEST_VECTOR_BINARY")
	}
	engine := NewFilterEngine(t.Context(), binary)
	formats := []string{"JSONL", "CSV", "TSV", "postgres"}
	if numeric {
		formats = []string{"JSONL", "CSV"}
	}
	for _, kind := range formats {
		t.Run(kind, func(t *testing.T) {
			route := testCollectorRoute()
			def := &route.Rule.Definition
			raw := []string{
				`{"message":"login password=private","password":"private","count":-3,"user":"a","ok":true}`,
				`{"message":"=invalid, value","user":"b","count":9,"ok":false}`,
				`{"message":"excluded","user":"b","count":1,"ok":false}`,
			}
			if kind == "postgres" {
				raw = []string{
					`{"user":"app_a","timestamp":"2026-12-03 12:20:20.233 UTC","error_severity":"LOG","message":"duration: 0.4 ms  statement: SELECT 1"}`,
					`{"user":"app_b","timestamp":"2026-12-03 12:20:20.233 UTC","error_severity":"LOG","message":"duration: 0.4 ms  statement: SELECT 2"}`,
				}
			} else {
				def.Parser = "json"
				def.Format = Format{Codec: kind, Separator: ",", Fields: []Field{
					{"message", "message", "string", "", true}, {"app.count", "count", "integer", "", true},
					{"app.password", "password", "string", "", true}, {"timestamp", "time", "timestamp", "", true},
				}}
				def.Filter = &Filter{"OR", []Condition{{"app.user", "equals", "a"}, {"app.count", "regex", "^9$"}}}
				if numeric {
					raw[1] = strings.Replace(raw[1], `"count":9`, `"count":1000000`, 1)
					def.Filter.Conditions[1] = Condition{"app.count", "equals", "1000000"}
				}
				if kind == "TSV" {
					def.Filter = &Filter{"AND", []Condition{{"app.user", "equals", "a"}, {"app.ok", "equals", "true"}}}
				}
			}
			program, err := route.program()
			require.NoError(t, err)
			config, err := json.Marshal(map[string]any{
				"sources":    map[string]any{"input": map[string]any{"type": "stdin", "decoding": map[string]string{"codec": "json"}}},
				"transforms": map[string]any{"check": map[string]any{"type": "remap", "inputs": []string{"input"}, "source": ".timestamp = parse_timestamp!(.instant, format: \"%+\")\n" + program, "drop_on_error": true, "drop_on_abort": true}},
				"sinks":      map[string]any{"out": map[string]any{"type": "console", "inputs": []string{"check"}, "encoding": map[string]string{"codec": "text"}}},
			})
			require.NoError(t, err)
			file := filesystem.JoinPaths(t.TempDir(), "config.json")
			require.NoError(t, os.WriteFile(file, config, 0600))
			var input, want bytes.Buffer
			for _, line := range raw {
				event := route.Meta
				event.Time = time.Date(2026, 12, 13, 0, 1, 2, 345000000, time.FixedZone("ICT", 7*3600))
				event.Message = line
				event.Stream = "stdout"
				require.NoError(t, json.NewEncoder(&input).Encode(map[string]any{"instant": event.Time, "message": line, "container_id": event.ContainerID, "stream": event.Stream}))
				b, err := def.EncodeWithFilter(event, engine)
				if errors.Is(err, ErrFiltered) {
					continue
				}
				require.NoError(t, err)
				want.Write(b)
			}
			cmd := exec.CommandContext(t.Context(), binary, "--config", file, "--threads", "1")
			cmd.Env = []string{"VECTOR_LOG=error"}
			cmd.Stdin = &input
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			require.NotEmpty(t, want.Bytes())
			require.NotContains(t, string(out), "private")
			if def.Format.Codec == "JSONL" {
				expected := strings.Split(strings.TrimSpace(want.String()), "\n")
				actual := strings.Split(strings.TrimSpace(string(out)), "\n")
				require.Len(t, actual, len(expected))
				for i, row := range actual {
					require.JSONEq(t, expected[i], row)
				}
			} else {
				parse := func(b []byte) [][]string {
					r := csv.NewReader(bytes.NewReader(b))
					if kind == "TSV" {
						r.Comma = '\t'
					}
					all, err := r.ReadAll()
					require.NoError(t, err)
					return all
				}
				require.Equal(t, parse(want.Bytes()), parse(out))
			}
		})
	}
}
