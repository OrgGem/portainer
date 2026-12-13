package logexport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/segmentio/encoding/json"
)

const MaxJobBytes = 64 << 20
const MaxHostBytes = 1 << 30

var ErrStorage = errors.New("host log directory is unavailable or full")
var ErrCollector = errors.New("Vector unavailable or backlogged")
var safeRoot = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)

type Host struct {
	root         *os.Root
	path, binary string
	ctx          context.Context
	mu           sync.Mutex
	input        io.WriteCloser
	writerDone   chan struct{}
	failed       atomic.Bool
	budget       atomic.Int64
	limit        int64
	measureMu    sync.Mutex
	recent       map[string]time.Time
}

// OpenHost requires an operator-provisioned private directory. No client
// supplied configuration may select the host root or executable.
func OpenHost(ctx context.Context, path, binary string) (*Host, error) {
	if !safeRoot.MatchString(path) || filepath.Clean(path) != path || path == "/" {
		return nil, ErrStorage
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, ErrStorage
	}
	limit := int64(MaxHostBytes)
	if raw := os.Getenv("PORTAINER_LOG_EXPORT_MAX_MIB"); raw != "" {
		mib, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || mib < 1 {
			return nil, ErrStorage
		}
		limit = mib << 20
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, ErrStorage
	}
	h := &Host{root: root, path: path, binary: binary, ctx: ctx, limit: limit, recent: make(map[string]time.Time)}
	h.measure()
	go func() {
		timer := time.NewTicker(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				h.measure()
			case <-ctx.Done():
				h.mu.Lock()
				if h.input != nil {
					_ = h.input.Close()
				}
				h.mu.Unlock()
				_ = root.Close()
				return
			}
		}
	}()
	return h, nil
}
func (h *Host) measure() {
	h.measureMu.Lock()
	defer h.measureMu.Unlock()
	h.mu.Lock()
	for path, last := range h.recent {
		if time.Since(last) > 5*time.Minute {
			delete(h.recent, path)
		}
	}
	h.mu.Unlock()
	left := h.limit
	err := fs.WalkDir(h.root.FS(), ".", func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return ErrStorage
		}
		f, err := d.Info()
		if err != nil {
			return err
		}
		left -= f.Size()
		return nil
	})
	if err != nil {
		left = 0
	}
	h.budget.Store(left)
}

func (h *Host) LimitBytes() int64     { return h.limit }
func (h *Host) RemainingBytes() int64 { return max(0, h.budget.Load()) }
func (h *Host) Available() bool       { return h != nil && h.budget.Load() > 0 }
func (h *Host) Live() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.input != nil && !h.failed.Load()
}

type diagnostics struct{ failed *atomic.Bool }

func (d diagnostics) Write(p []byte) (int, error) {
	// Vector runs with error-only logging. Never retain event data in diagnostics.
	if len(p) > 0 {
		d.failed.Store(true)
	}
	return len(p), nil
}

func (h *Host) Start() error {
	if !h.Available() {
		return ErrStorage
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.input != nil {
		if h.failed.Load() {
			return ErrCollector
		}
		return nil
	}
	if !filepath.IsAbs(h.binary) || h.ctx.Err() != nil {
		return ErrCollector
	}
	// Keep configuration static across rule edits. Only the trusted relative
	// partition and the already encoded line ever cross the stdin boundary.
	config := fmt.Sprintf(`{"data_dir":%q,"sources":{"portainer":{"type":"stdin","decoding":{"codec":"json"},"max_length":4194304}},"sinks":{"host":{"type":"file","inputs":["portainer"],"path":"%s/{{ relative }}","base_dir":%q,"idle_timeout_secs":1,"encoding":{"codec":"text"},"framing":{"method":"newline_delimited"}}}}`, h.path, h.path, h.path)
	file := ".vector-" + uuid.NewString() + ".json"
	if err := h.root.WriteFile(file, []byte(config), 0600); err != nil {
		return ErrStorage
	}
	cmd := exec.CommandContext(h.ctx, h.binary, "--config", filesystem.JoinPaths(h.path, file), "--threads", "1")
	cmd.Env = []string{"VECTOR_LOG=error", "HOME=" + h.path}
	cmd.Stderr = diagnostics{&h.failed}
	h.failed.Store(false)
	pipe, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		if pipe != nil {
			_ = pipe.Close()
		}
		_ = h.root.Remove(file)
		return ErrCollector
	}
	h.input = pipe
	done := make(chan struct{})
	h.writerDone = done
	go func() {
		defer close(done)
		if err := cmd.Wait(); err != nil {
			h.failed.Store(true)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.input = nil
		_ = h.root.Remove(file)
	}()
	return nil
}

func (h *Host) Send(path string, line []byte) error {
	if !filepath.IsLocal(path) || len(path) > 1024 {
		return ErrStorage
	}
	data, err := json.Marshal(map[string]string{"message": strings.TrimSuffix(string(line), "\n"), "relative": path})
	if err != nil || len(data) > 4<<20-1 {
		return ErrLimit
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.input == nil || h.failed.Load() {
		return ErrCollector
	}
	if h.budget.Add(-int64(len(line))) < 0 {
		return ErrStorage
	}
	h.recent[path] = time.Now()
	pipe := h.input
	timer := time.AfterFunc(3*time.Second, func() { _ = pipe.Close() })
	defer timer.Stop()
	if _, err := pipe.Write(append(data, '\n')); err != nil {
		return ErrCollector
	}
	return nil
}

// Publish atomically within the host root. A failed, cancelled or oversized
// job never exposes a partial final file.
func (h *Host) Publish(ctx context.Context, path string, write func(func([]byte) error) error) error {
	if !h.Available() || !filepath.IsLocal(path) {
		return ErrStorage
	}
	if err := h.root.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return ErrStorage
	}
	tmp := path + ".partial"
	f, err := h.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return ErrStorage
	}
	defer func() { _ = h.root.Remove(tmp) }()
	total := 0
	err = write(func(data []byte) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		total += len(data)
		if total > MaxJobBytes {
			return ErrLimit
		}
		if h.budget.Add(-int64(len(data))) < 0 {
			return ErrStorage
		}
		if _, e := f.Write(data); e != nil {
			return ErrStorage
		}
		return nil
	})
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil || ctx.Err() != nil || h.root.Rename(tmp, path) != nil {
		return ErrStorage
	}
	return nil
}
