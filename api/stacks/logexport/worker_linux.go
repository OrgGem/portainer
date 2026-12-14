package logexport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/segmentio/encoding/json"
	"golang.org/x/sys/unix"
)

// WorkerPolicy belongs to a single private Docker volume. Only explicitly
// listed Host destinations accept writes. Zero days keeps files indefinitely.
type WorkerPolicy struct {
	EnvironmentID portainer.EndpointID
	QuotaMiB      int64
	Destinations  map[string]int
}

// StorageWorker is the sole writer on this volume. The lock covers both
// admission and retention. Nothing in this process requires the Docker API.
type StorageWorker struct {
	mu            sync.Mutex
	host          *Host
	lock          *os.File
	syncDirectory func() error
	policy        WorkerPolicy
	status        WorkerStatus
	previews      map[string]retentionPreview
	overrides     map[string]int
}

func OpenStorageWorker(dir string, raw []byte, remove bool) (*StorageWorker, error) {
	var policy WorkerPolicy
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if len(raw) > 65536 || d.Decode(&policy) != nil || !errors.Is(d.Decode(new(any)), io.EOF) || policy.EnvironmentID < 1 ||
		policy.QuotaMiB < 1 || policy.QuotaMiB > 1<<30 || len(policy.Destinations) == 0 || len(policy.Destinations) > 64 {
		return nil, ErrInvalid
	}
	for id, days := range policy.Destinations {
		if !destinationID.MatchString(id) || days < 0 || days > 3650 {
			return nil, ErrInvalid
		}
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, ErrStorage
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	lock, err := root.Open(".")
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		_ = lock.Close()
		_ = root.Close()
		return nil, ErrConflict
	}
	h := &Host{root: root, limit: policy.QuotaMiB << 20}
	h.measure()
	w := &StorageWorker{overrides: map[string]int{}, host: h, lock: lock, syncDirectory: lock.Sync, policy: policy, status: WorkerStatus{EnvironmentID: policy.EnvironmentID,
		LimitBytes: h.limit, DeleteExpired: remove, Retention: map[string]RetentionReport{}}}
	if err := w.loadOverrides(); err != nil {
		w.Close()
		return nil, err
	}
	return w, nil
}

func (w *StorageWorker) EnvironmentID() portainer.EndpointID {
	return w.policy.EnvironmentID
}

func (w *StorageWorker) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.host.root.Close()
	_ = w.lock.Close()
}

func (w *StorageWorker) Sweep(ctx context.Context, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, days := range w.policy.Destinations {
		if days == 0 || ctx.Err() != nil {
			continue
		}
		result, err := w.host.retain(ctx, w.policy.EnvironmentID, id, RetentionPolicy{ContinuousDays: days}, now, w.status.DeleteExpired, false)
		if err != nil {
			result.Problem = "Cannot inspect destination"
		}
		w.status.Retention[id] = result
	}
	w.host.measure()
}

func (w *StorageWorker) validPath(name string) bool {
	if len(name) > 1024 || !fs.ValidPath(name) {
		return false
	}
	parts := strings.Split(name, "/")
	n := len(parts)
	if n < 10 || parts[0] != fmt.Sprintf("env-%d", w.policy.EnvironmentID) || !strings.HasPrefix(parts[1], "host-") {
		return false
	}
	if !destinationID.MatchString(strings.TrimPrefix(parts[1], "host-")) {
		return false
	}
	match := partition.FindStringSubmatch(strings.Join(parts[n-6:], "/"))
	if match == nil || strings.Contains(parts[n-1], ".replay-") || !validExportPrefix(parts[2:n-6]) {
		return false
	}
	_, err := time.Parse("2006/01/02/15", match[1])
	return err == nil
}

// Descend one level at a time. Never create a directory below a symlink,
// even if the link points to a different destination within the volume.
func workerDirectory(root *os.Root, dir string) (*os.Root, error) {
	parent := root
	for part := range strings.SplitSeq(dir, "/") {
		err := parent.Mkdir(part, 0700)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			if parent != root {
				_ = parent.Close()
			}
			return nil, err
		}
		child, err := openExportDir(parent, part)
		if parent != root {
			_ = parent.Close()
		}
		if err != nil {
			return nil, err
		}
		parent = child
	}
	return parent, nil
}

func (w *StorageWorker) writableBytes() int64 {
	remaining := w.host.RemainingBytes()
	if w.status.ManageRetention {
		return max(0, remaining-retentionReserve)
	}
	return remaining
}

func (w *StorageWorker) appendLine(name string, line []byte) error {
	h := w.host
	if int64(len(line)) > w.writableBytes() {
		return ErrLimit
	}
	var stat unix.Statfs_t
	if unix.Fstatfs(int(w.lock.Fd()), &stat) != nil || stat.Bsize <= 0 {
		return ErrLimit
	}
	// Linux reports a 32- or 64-bit block size depending on architecture.
	// Round up the reservation instead of multiplying all free blocks.
	block := uint64(stat.Bsize)
	needed := uint64(min(h.limit/20, 64<<20)) + uint64(len(line))
	if stat.Bavail < (needed+block-1)/block {
		return ErrLimit
	}
	dir, err := workerDirectory(h.root, path.Dir(name))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	f, err := dir.OpenFile(path.Base(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	var file unix.Stat_t
	if unix.Fstat(int(f.Fd()), &file) != nil || file.Mode&unix.S_IFMT != unix.S_IFREG || file.Nlink != 1 {
		return ErrStorage
	}
	if _, err = f.Write(line); err == nil {
		err = f.Sync()
	}
	if err != nil {
		if f.Truncate(file.Size) != nil {
			h.budget.Store(0)
		}
		return err
	}
	h.budget.Add(-int64(len(line)))
	return nil
}

func (w *StorageWorker) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == "/retention" {
		w.retentionChange(out, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/status" {
		w.mu.Lock()
		w.status.Days = w.policy.Destinations
		w.status.RemainingBytes = w.writableBytes()
		body, err := json.Marshal(w.status)
		w.mu.Unlock()
		if err != nil {
			out.WriteHeader(http.StatusInternalServerError)
			return
		}
		out.Header().Set("Content-Type", "application/json")
		_, _ = out.Write(body)
		return
	}
	name, ok := strings.CutPrefix(r.URL.Path, "/write/")
	if r.Method != http.MethodPost || !ok || !w.validPath(name) {
		out.WriteHeader(http.StatusBadRequest)
		return
	}
	line, err := io.ReadAll(http.MaxBytesReader(out, r.Body, 4<<20))
	if err != nil || len(line) == 0 {
		out.WriteHeader(http.StatusBadRequest)
		return
	}
	if line[len(line)-1] != '\n' {
		line = append(line, '\n')
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	// A valid new rule can arrive before the operator has mounted its
	// policy. Return a retryable status instead of dropping the event.
	dest := strings.TrimPrefix(strings.SplitN(name, "/", 3)[1], "host-")
	_, approved := w.policy.Destinations[dest]
	if !approved || r.Context().Err() != nil || w.appendLine(name, line) != nil {
		w.status.Deferred++
		out.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.status.Written++
	out.WriteHeader(http.StatusNoContent)
}
