package compose

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/docker/cli/cli/command"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/stretchr/testify/require"
)

func TestParseProcMeminfoAvailable(t *testing.T) {
	t.Parallel()

	sample := `MemTotal:       33554432 kB
MemFree:         2097152 kB
MemAvailable:   12582912 kB
Buffers:          524288 kB
Cached:          8388608 kB
`
	got, err := parseProcMeminfoAvailable(sample)
	require.NoError(t, err)
	require.Equal(t, int64(12582912)*1024, got)

	clamped, err := parseProcMeminfoAvailable("MemTotal: 4096 kB\nMemAvailable: 8192 kB\n")
	require.NoError(t, err)
	require.Equal(t, int64(4096)*1024, clamped)

	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{name: "missing MemAvailable", input: "MemTotal: 33554432 kB\nMemFree: 1024 kB\n", want: "does not report MemAvailable"},
		{name: "zero MemAvailable", input: "MemTotal: 33554432 kB\nMemAvailable: 0 kB\n", want: "no available memory"},
		{name: "negative value", input: "MemAvailable: -100 kB\n", want: "invalid value"},
		{name: "missing unit", input: "MemAvailable: 1024\n", want: "missing a unit"},
		{name: "unknown unit", input: "MemAvailable: 1024 GiB\n", want: "unsupported unit"},
		{name: "zero MemTotal", input: "MemTotal: 0 kB\nMemAvailable: 1024 kB\n", want: "invalid MemTotal"},
		{name: "overflow", input: "MemAvailable: 9223372036854775807 kB\n", want: "overflows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseProcMeminfoAvailable(tc.input)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

type fakeHostMemoryDockerState struct {
	mu           sync.Mutex
	created      bool
	networkMode  container.NetworkMode
	env          []string
	removedIDs   []string
	exitCode     int64
	stdout       string
	stderr       string
	startedCh    chan struct{}
}

func newFakeHostMemoryDockerServer(t *testing.T, stdout, stderr string, exitCode int64) (*httptest.Server, *fakeHostMemoryDockerState) {
	t.Helper()
	state := &fakeHostMemoryDockerState{
		stdout:    stdout,
		stderr:    stderr,
		exitCode:  exitCode,
		startedCh: make(chan struct{}),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/version"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"ApiVersion": "1.47", "MinAPIVersion": "1.24"})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/images/") && strings.HasSuffix(r.URL.Path, "/json"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "sha256:buildkit"})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create"):
			var body struct {
				Env        []string            `json:"Env"`
				HostConfig container.HostConfig `json:"HostConfig"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			state.mu.Lock()
			state.created = true
			state.env = body.Env
			state.networkMode = body.HostConfig.NetworkMode
			state.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "mem-probe-123", "Warnings": []string{}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/mem-probe-123/attach"):
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_ = buf.Flush()
			<-state.startedCh
			if state.stdout != "" {
				sw := stdcopy.NewStdWriter(conn, stdcopy.Stdout)
				_, _ = sw.Write([]byte(state.stdout))
			}
			if state.stderr != "" {
				ew := stdcopy.NewStdWriter(conn, stdcopy.Stderr)
				_, _ = ew.Write([]byte(state.stderr))
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/mem-probe-123/start"):
			close(state.startedCh)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/mem-probe-123/wait"):
			<-state.startedCh
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(container.WaitResponse{StatusCode: state.exitCode})
		case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/containers/mem-probe-123"):
			state.mu.Lock()
			state.removedIDs = append(state.removedIDs, "mem-probe-123")
			state.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, state
}

func TestReadHostAvailableMemoryProbeContainer(t *testing.T) {
	t.Parallel()

	server, state := newFakeHostMemoryDockerServer(
		t,
		"MemTotal:       16777216 kB\nMemFree:         1048576 kB\nMemAvailable:    6291456 kB\n",
		"",
		0,
	)
	var available int64
	err := withTestDockerClient(t.Context(), server, func(ctx context.Context, cli *command.DockerCli) error {
		var err error
		available, err = readHostAvailableMemory(ctx, cli)
		return err
	})
	require.NoError(t, err)
	require.Equal(t, int64(6291456)*1024, available)
	require.True(t, state.created)
	require.Equal(t, container.NetworkMode("none"), state.networkMode)
	require.Contains(t, state.env, managedBuilderMarker)
	require.Equal(t, []string{"mem-probe-123"}, state.removedIDs)
}

func TestReadHostAvailableMemoryFailsClosedOnProbeError(t *testing.T) {
	t.Parallel()

	server, state := newFakeHostMemoryDockerServer(t, "", "permission denied", 1)
	err := withTestDockerClient(t.Context(), server, func(ctx context.Context, cli *command.DockerCli) error {
		_, err := readHostAvailableMemory(ctx, cli)
		return err
	})
	require.ErrorContains(t, err, "exit code 1")
	require.ErrorContains(t, err, "permission denied")
	require.Equal(t, []string{"mem-probe-123"}, state.removedIDs)
}
