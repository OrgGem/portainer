package logexport

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestS3DiskBufferIsolationAndReplay(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT", dir)
	t.Setenv("PORTAINER_LOG_EXPORT_BUFFER_MIB", "100")
	t.Setenv("PORTAINER_LOG_EXPORT_ROOT", "")
	r := Rule{ID: testHost, Version: 1, EnabledAt: 1000, EnabledBy: 1, Definition: Definition{DestinationID: testHost}}
	_, err := archiveTarget.Buffer(r)
	require.ErrorIs(t, err, ErrStorage)
	t.Setenv("PORTAINER_LOG_EXPORT_BUFFER_MIB", "300")
	buffer, err := archiveTarget.Buffer(r)
	require.NoError(t, err)
	newer := r
	newer.Version++
	v, err := archiveTarget.Buffer(newer)
	require.NoError(t, err)
	require.NotEqual(t, buffer.Dir, v.Dir)
	newer = r
	newer.EnabledAt++
	next, err := archiveTarget.Buffer(newer)
	require.NoError(t, err)
	require.NotEqual(t, buffer.Dir, next.Dir)
	other := archiveTarget
	other.Prefix = "another"
	alt, err := other.Buffer(r)
	require.NoError(t, err)
	require.NotEqual(t, buffer.Dir, alt.Dir)
	binary := os.Getenv("TEST_VECTOR_BINARY")
	if binary == "" {
		t.Skip("set TEST_VECTOR_BINARY to exercise disk replay")
	}
	var online atomic.Bool
	rejected := make(chan bool, 1)
	uploads := make(chan []byte, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "PUT" {
			w.WriteHeader(405)
			return
		}
		if !online.Load() {
			select {
			case rejected <- true:
			default:
			}
			w.WriteHeader(503)
			return
		}
		data, _ := io.ReadAll(req.Body)
		uploads <- data
	}))
	defer server.Close()
	start := func(b DiskBuffer, identity string) *Archive {
		sink := archiveTarget.vectorConfig(testHost, "jsonl")
		sink["force_path_style"] = true
		sink["endpoint"] = server.URL
		sink["batch"] = map[string]any{"timeout_secs": 1, "max_bytes": 1024}
		a, err := launchVector(t.Context(), binary, sink, []string{"AWS_ACCESS_KEY_ID=" + identity, "AWS_SECRET_ACCESS_KEY=fake", "AWS_EC2_METADATA_DISABLED=true", "VECTOR_LOG=error"}, b)
		require.NoError(t, err)
		return a
	}
	line := []byte("{\"marker\":\"before-restart\"}\n")
	first := start(buffer, "review1")
	require.NoError(t, first.Send("stack-1/api/rule-1/v1/2026/12/13/10", line))
	select {
	case <-rejected:
	case <-first.done:
		t.Fatal("Vector exited during disk buffer initialization")
	case <-time.After(10 * time.Second):
		t.Fatal("no S3 request")
	}
	first.Close(false)
	<-first.done
	require.Positive(t, buffer.Bytes())
	online.Store(true)
	second := start(next, "review2")
	second.Close(true)
	select {
	case <-second.done:
	case <-time.After(6 * time.Second):
		t.Fatal("new activation did not finish")
	}
	require.Empty(t, uploads)
	resumed := start(buffer, "review2")
	defer resumed.Close(false)
	select {
	case body := <-uploads:
		z, err := gzip.NewReader(bytes.NewReader(body))
		require.NoError(t, err)
		data, err := io.ReadAll(z)
		require.NoError(t, err)
		require.NoError(t, z.Close())
		require.Equal(t, line, data)
	case <-time.After(12 * time.Second):
		t.Fatal("pending event not recovered")
	}
}
