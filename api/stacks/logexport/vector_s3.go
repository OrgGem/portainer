package logexport

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/segmentio/encoding/json"
)

const ArchiveQueueEvents = 64

// A writer belongs to one activation, across all its replicas. Isolating the
// buffer prevents failed uploads from blocking Host or reaching another bucket.
type Archive struct {
	mu     sync.Mutex
	closed bool
	input  io.WriteCloser
	cancel context.CancelFunc
	done   chan struct{}
	failed atomic.Bool
}

func (t S3Target) vectorConfig(id, ext string) map[string]any {
	t = t.WithDefaults()
	return map[string]any{
		"type": "aws_s3", "inputs": []string{"portainer"}, "bucket": t.Bucket, "region": t.Region,
		"key_prefix":  t.Root(id) + "continuous/{{ relative }}/",
		"compression": "gzip", "filename_extension": ext + ".gz", "filename_time_format": "%s", "filename_append_uuid": true,
		"content_type": ContentType(ext), "content_encoding": "gzip",
		"encoding": map[string]any{"codec": "text"}, "framing": map[string]any{"method": "newline_delimited"},
		"batch":       map[string]any{"max_bytes": t.BatchMiB << 20, "timeout_secs": t.BatchSeconds},
		"buffer":      map[string]any{"type": "memory", "max_events": ArchiveQueueEvents, "when_full": "block"},
		"request":     map[string]any{"concurrency": 1, "timeout_secs": 30},
		"healthcheck": map[string]any{"enabled": false},
	}
}

// Pass only workload identity settings, never the server's general credentials,
// profiles, home directory or destination overrides.
func roleEnvironment() []string {
	out := []string{"VECTOR_LOG=error"}
	for _, k := range []string{"AWS_ROLE_ARN", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ROLE_SESSION_NAME", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", "AWS_EC2_METADATA_DISABLED", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy", "SSL_CERT_FILE"} {
		if v := os.Getenv(k); v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func (t S3Target) Start(ctx context.Context, binary, id, ext string, buffer DiskBuffer) (*Archive, error) {
	if !destinationID.MatchString(id) || ContentType(ext) == "" || ext == "json" {
		return nil, ErrInvalid
	}
	return launchVector(ctx, binary, t.vectorConfig(id, ext), roleEnvironment(), buffer)
}

func startArchive(ctx context.Context, binary string, sink map[string]any, env []string) (*Archive, error) {
	return launchVector(ctx, binary, sink, env, DiskBuffer{})
}
func launchVector(ctx context.Context, binary string, sink map[string]any, env []string, buffer DiskBuffer) (*Archive, error) {
	if !filepath.IsAbs(binary) || ctx.Err() != nil {
		return nil, ErrCollector
	}
	dir, err := os.MkdirTemp("", "portainer-vector-")
	if err != nil {
		return nil, ErrStorage
	}
	started := false
	defer func() {
		if !started {
			_ = os.RemoveAll(dir)
		}
	}()
	config := map[string]any{"data_dir": dir, "sources": map[string]any{"portainer": map[string]any{"type": "stdin", "decoding": map[string]string{"codec": "json"}, "max_length": 4194304}}, "sinks": map[string]any{"archive": sink}}
	if buffer.Dir != "" {
		config["data_dir"] = buffer.Dir
		sink["buffer"] = map[string]any{"type": "disk", "max_size": buffer.Limit, "when_full": "block"}
	}
	if sink["type"] == "loki" {
		config["transforms"] = map[string]any{"event_time": map[string]any{"type": "remap", "inputs": []string{"portainer"}, "source": `.timestamp = parse_timestamp!(.timestamp, format: "%+")`}}
		sink["inputs"] = []string{"event_time"}
	}
	body, err := json.Marshal(config)
	file := dir + "/archive.json"
	if err != nil || os.WriteFile(file, body, 0600) != nil {
		return nil, ErrStorage
	}
	ctx, cancel := context.WithCancel(ctx)
	a := &Archive{done: make(chan struct{}), cancel: cancel}
	cmd := exec.CommandContext(ctx, binary, "--config", file, "--threads", "1")
	cmd.Env = append(env, "HOME="+dir)
	cmd.Stderr = diagnostics{&a.failed}
	a.input, err = cmd.StdinPipe()
	if err != nil || cmd.Start() != nil {
		cancel()
		if a.input != nil {
			_ = a.input.Close()
		}
		return nil, ErrCollector
	}
	started = true
	go func() {
		if cmd.Wait() != nil {
			a.failed.Store(true)
		}
		cancel()
		_ = os.RemoveAll(dir)
		close(a.done)
	}()
	return a, nil
}
func (a *Archive) Live() bool {
	if a == nil {
		return false
	}
	select {
	case <-a.done:
		return false
	default:
		return true
	}
}
func (a *Archive) Failed() bool { return a != nil && a.failed.Load() }
func (a *Archive) Send(relative string, line []byte) error {
	if !filepath.IsLocal(relative) || len(relative) > 800 || !a.Live() {
		return ErrCollector
	}
	return a.send(map[string]string{"message": strings.TrimSuffix(string(line), "\n"), "relative": relative})
}
func (a *Archive) send(fields map[string]string) error {
	if !a.Live() {
		return ErrCollector
	}
	data, err := json.Marshal(fields)
	if err != nil || len(data) >= 4<<20 {
		return ErrLimit
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrCollector
	}
	// Bound blocking on a full buffer. A stuck sink must not delay revocation.
	timer := time.AfterFunc(3*time.Second, a.cancel)
	defer timer.Stop()
	if _, err = a.input.Write(append(data, '\n')); err != nil {
		return ErrCollector
	}
	return nil
}

// Normal stops close stdin to flush the last partition. Revocation cancels
// immediately and never tries to send pending events on behalf of a former admin.
func (a *Archive) Close(flush bool) {
	if a == nil {
		return
	}
	if !flush {
		a.mu.Lock()
		a.closed = true
		a.mu.Unlock()
		a.cancel()
		return
	}
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		_ = a.input.Close()
	}
	a.mu.Unlock()
	go func() {
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-a.done:
		case <-timer.C:
			a.cancel()
		}
	}()
}
