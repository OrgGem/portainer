package traffic

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

// Exercise the real Docker source, managed VRL and file sink together. The
// only path substitutions are the two mount points in the test process.
func captureGatewayLogs(t *testing.T, id string) func() {
	t.Helper()
	bin := os.Getenv("TEST_VECTOR_BINARY")
	if bin == "" {
		return func() {}
	}
	dir := t.TempDir()
	var fields []logexport.Field
	for _, name := range []string{"client_ip", "method", "path", "status", "bytes", "duration_ms", "target", "backend"} {
		kind := "string"
		if name == "status" || name == "bytes" || name == "duration_ms" {
			kind = "integer"
		}
		fields = append(fields, logexport.Field{Name: name, Type: kind, Source: "app." + name, Enabled: true})
	}
	cfg, err := logexport.CollectorConfig([]logexport.CollectorRoute{{
		EnvironmentID: 7, Meta: logexport.Event{Environment: "test", ContainerID: id, ContainerName: "proxy"}, Directory: "gateway",
		Rule: logexport.Rule{ID: uuid.NewString(), EnabledAt: 1, EnabledBy: 1, Definition: logexport.Definition{
			DestinationID: uuid.NewString(), Parser: "json", Stream: "stdout", TemplateID: "haproxy",
			Format: logexport.Format{Codec: "JSONL", Separator: ",", Fields: fields},
		}},
	}})
	require.NoError(t, err)
	file := filepath.Join(dir, "vector.json")
	cfg = bytes.ReplaceAll(cfg, []byte("/var/lib/vector"), []byte(dir))
	cfg = bytes.ReplaceAll(cfg, []byte("/exports"), []byte(dir))
	require.NoError(t, os.WriteFile(file, cfg, 0600))
	cmd := exec.CommandContext(t.Context(), bin, "--config", file, "--threads", "1")
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Log(diagnostics.String())
		}
	})
	return func() {
		require.Eventually(t, func() bool {
			paths, _ := filepath.Glob(filepath.Join(dir, "gateway", "*", "*", "*", "*.jsonl"))
			for _, path := range paths {
				b, err := os.ReadFile(path)
				if err != nil {
					continue
				}
				for _, line := range strings.Split(string(b), "\n") {
					var row struct {
						Client               string `json:"client_ip"`
						Status               int
						Method, Path, Target string
					}
					if json.Unmarshal([]byte(line), &row) == nil && row.Client != "" && row.Method == "GET" && row.Status == 429 && row.Path == "/" && (row.Target == "7/111/web" || row.Target == "7/111/next") {
						return true
					}
				}
			}
			return false
		}, 12*time.Second, 250*time.Millisecond, "no projected HAProxy rate-limit record in Vector archive")
	}
}
