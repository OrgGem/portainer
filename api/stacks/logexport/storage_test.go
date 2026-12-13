package logexport

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func TestStorageForInstall(t *testing.T) {
	raw := `[{"EnvironmentID":2,"HostID":"daemon-a","HostWorker":true,"Host":{"DiskMiB":300,"WhenFull":"block"},"Loki":{"WhenFull":"drop_newest"}}]`
	p, err := StorageForInstall(raw, 2, "daemon-a")
	require.NoError(t, err)
	require.True(t, p.HostWorker)
	require.Equal(t, 300, p.Host.DiskMiB)
	require.Equal(t, "drop_newest", p.Loki.WhenFull)
	require.Nil(t, p.S3)
	for _, s := range []string{raw + "[]", "null", strings.Replace(raw, "300", "299", 1), strings.Replace(raw, "300", "4097", 1), strings.Replace(raw, "300", "0", 1), strings.Replace(raw, "block", "discard", 1), strings.Replace(raw, "HostWorker", "Typo", 1), raw[:len(raw)-1] + "," + raw[1:]} {
		_, err = StorageForInstall(s, 2, "daemon-a")
		require.ErrorIs(t, err, ErrInvalid, s)
	}
	_, err = StorageForInstall(raw, 3, "daemon-a")
	require.ErrorIs(t, err, ErrConflict)
	_, err = StorageForInstall(raw, 2, "daemon-b")
	require.ErrorIs(t, err, ErrConflict)
	p, err = StorageForInstall(raw, 3, "daemon-b")
	require.NoError(t, err)
	require.Nil(t, p)
}

func TestStoragePerActivation(t *testing.T) {
	a := testCollectorRoute()
	a.Storage = &CollectorStorage{S3: &QueuePolicy{DiskMiB: 300, WhenFull: "block"}}
	a.S3 = &S3Target{EnvironmentID: 2, Bucket: "bucket", Region: "us-east-1", Prefix: "tenant"}
	b := a
	b.Meta.ContainerID = strings.Repeat("b", 64)
	cfg, err := CollectorConfig([]CollectorRoute{a, b})
	require.NoError(t, err)
	var graph struct {
		Sinks map[string]struct {
			Inputs []string
			Buffer struct {
				Type string
				Size int64 `json:"max_size"`
			}
		}
	}
	require.NoError(t, json.Unmarshal(cfg, &graph))
	require.Len(t, graph.Sinks, 1)
	for _, sink := range graph.Sinks {
		require.Len(t, sink.Inputs, 2)
		require.Equal(t, "disk", sink.Buffer.Type)
		require.EqualValues(t, 300<<20, sink.Buffer.Size)
	}
	b.Rule.EnabledAt++
	cfg, err = CollectorConfig([]CollectorRoute{a, b})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(cfg, &graph))
	require.Len(t, graph.Sinks, 2)
}

// Feed the production HTTP sink without Docker. The isolated endpoint refuses
// writes until recovery. A second sink must progress beyond the 64-event queue
// when the operator explicitly chose to discard overflow.
func TestVectorStorageOutage(t *testing.T) {
	binary := os.Getenv("TEST_VECTOR_BINARY")
	if binary == "" {
		t.Skip("set TEST_VECTOR_BINARY to Vector 0.63")
	}
	for _, mode := range []string{"disk", "drop_newest"} {
		t.Run(mode, func(t *testing.T) {
			var up atomic.Bool
			var attempts atomic.Int64
			var mu sync.Mutex
			var received []string
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				b, err := io.ReadAll(r.Body)
				if !up.Load() || err != nil {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				mu.Lock()
				received = append(received, strings.TrimSpace(string(b)))
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			}))
			defer target.Close()

			count := 12
			if mode == "drop_newest" {
				count = 20000
			}
			route := testCollectorRoute()
			route.Directory = "env-2/host-" + route.Rule.Definition.DestinationID + "/" + route.Directory
			route.Storage = &CollectorStorage{HostWorker: true, Host: &QueuePolicy{DiskMiB: 300, WhenFull: "block"}}
			config, err := CollectorConfig([]CollectorRoute{route})
			require.NoError(t, err)
			var graph map[string]any
			require.NoError(t, json.Unmarshal(config, &graph))
			var sink map[string]any
			for _, s := range graph["sinks"].(map[string]any) {
				sink = s.(map[string]any)
			}
			if mode == "drop_newest" {
				// Use the same bounded queue a Loki sink can select.
				loki := CollectorRoute{Storage: &CollectorStorage{Loki: &QueuePolicy{WhenFull: "drop_newest"}}, Loki: &LokiTarget{}}
				require.NoError(t, loki.configureStorage(sink, ""))
			}
			sink["uri"] = strings.Replace(sink["uri"].(string), "http://"+WorkerAddress, target.URL, 1)
			sink["inputs"] = []string{"in"}
			dir := t.TempDir()
			logfile := dir + "/healthy.log"
			cfg, err := json.Marshal(map[string]any{
				"data_dir": dir,
				"sources": map[string]any{
					"in":      map[string]any{"type": "stdin", "decoding": map[string]string{"codec": "json"}},
					"metrics": map[string]any{"type": "internal_metrics", "scrape_interval_secs": 1},
				},
				"transforms": map[string]any{
					"drops":  map[string]any{"type": "filter", "inputs": []string{"metrics"}, "condition": `.name == "buffer_discarded_events_total" && .tags.buffer_id == "blocked" && .tags.intentional == "true"`},
					"record": map[string]any{"type": "metric_to_log", "inputs": []string{"drops"}},
				},
				"sinks": map[string]any{
					"blocked": sink,
					"healthy": map[string]any{"type": "file", "path": logfile, "inputs": []string{"in"}, "encoding": map[string]string{"codec": "text"}, "idle_timeout_secs": 1},
					"loss":    map[string]any{"type": "file", "path": dir + "/loss", "inputs": []string{"record"}, "encoding": map[string]string{"codec": "json"}, "idle_timeout_secs": 1},
				},
			})
			require.NoError(t, err)
			file := dir + "/vector.json"
			require.NoError(t, os.WriteFile(file, cfg, 0600))
			start := func(input string) func() {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
				t.Cleanup(cancel)
				cmd := exec.CommandContext(ctx, binary, "--config", file, "--threads", "1")
				cmd.Env = []string{"VECTOR_LOG=error"}
				cmd.Stderr = os.Stderr
				stdin, err := cmd.StdinPipe()
				require.NoError(t, err)
				require.NoError(t, cmd.Start())
				stop := sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = stdin.Close(); _ = cmd.Wait() })
				t.Cleanup(stop)
				_, err = io.WriteString(stdin, input)
				require.NoError(t, err)
				return stop
			}
			var input strings.Builder
			want := make([]string, count)
			for i := range count {
				want[i] = fmt.Sprintf("event-%04d", i)
				require.NoError(t, json.NewEncoder(&input).Encode(map[string]string{"message": want[i], "relative": route.Directory}))
			}
			stop := start(input.String())
			dropped := 0
			readLoss := func() {
				rows, _ := os.ReadFile(dir + "/loss")
				for line := range strings.Lines(string(rows)) {
					var record struct{ Counter struct{ Value float64 } }
					if json.Unmarshal([]byte(line), &record) == nil {
						dropped = max(dropped, int(record.Counter.Value))
					}
				}
			}

			require.Eventually(t, func() bool {
				data, _ := os.ReadFile(logfile)
				return attempts.Load() > 0 && strings.Count(string(data), "\n") == count
			}, 12*time.Second, 100*time.Millisecond)
			if mode == "disk" {
				// Give Vector two disk synchronization periods before SIGKILL.
				time.Sleep(time.Second)
				stop()
				up.Store(true)
				stop = start("")
			} else {
				require.Eventually(t, func() bool {
					readLoss()
					return dropped > 0
				}, 12*time.Second, 200*time.Millisecond)
				up.Store(true)
			}
			defer stop()
			require.Eventually(t, func() bool {
				mu.Lock()
				defer mu.Unlock()
				if mode != "disk" {
					readLoss()
				}
				return len(received)+dropped >= count
			}, 15*time.Second, 100*time.Millisecond)
			mu.Lock()
			defer mu.Unlock()
			if mode == "disk" {
				require.ElementsMatch(t, want, received)
			} else {
				require.Equal(t, count, len(received)+dropped)
			}
			t.Logf("healthy=%d delayed=%d", count, len(received))
		})
	}
}
