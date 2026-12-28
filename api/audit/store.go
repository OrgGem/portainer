package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/portainer/portainer/api/authlog"
	"github.com/portainer/portainer/api/filesystem"
	bolt "go.etcd.io/bbolt"
)

const MiB = 1 << 20

type Settings struct {
	Version            uint64        `json:"version"`
	StartedAt          int64         `json:"startedAt,omitempty"`
	Enabled            bool          `json:"enabled"`
	Categories         []string      `json:"categories"`
	ActivityDays       int           `json:"activityDays"`
	AuthenticationDays int           `json:"authenticationDays"`
	QuotaMiB           int64         `json:"quotaMiB"`
	MinFreeMiB         int64         `json:"minFreeMiB"`
	Destinations       []Destination `json:"destinations"`
}

func Defaults() Settings {
	return Settings{Version: 1, Categories: slices.Clone(categories[:len(categories)-1]), ActivityDays: 30, AuthenticationDays: 30, QuotaMiB: 1024, MinFreeMiB: 1024, Destinations: []Destination{}}
}
func (c Settings) Valid() bool {
	if c.ActivityDays < 1 || c.ActivityDays > 365 || c.AuthenticationDays < 1 || c.AuthenticationDays > 365 || c.QuotaMiB < 256 || c.QuotaMiB > 65536 || c.MinFreeMiB < 1024 || c.MinFreeMiB > 1048576 || len(c.Destinations) > 2 || !slices.Contains(c.Categories, "audit") {
		return false
	}
	for i, v := range c.Categories {
		if !ValidCategory(v) || slices.Contains(c.Categories[:i], v) {
			return false
		}
	}
	return true
}
func (c *Settings) captures(category string) bool {
	return c.Enabled && slices.Contains(c.Categories, category)
}

type Status struct {
	Recording bool   `json:"recording"`
	Partial   bool   `json:"partial"`
	Buffered  int    `json:"buffered"`
	Dropped   uint64 `json:"dropped"`
	UsedBytes int64  `json:"usedBytes"`
	FreeBytes int64  `json:"freeBytes"`
	Oldest    int64  `json:"oldest"`
	LastWrite int64  `json:"lastWrite"`
	StartedAt int64  `json:"startedAt"`
	Count     uint64 `json:"count"`
	Message   string `json:"message"`
}
type segment struct {
	name               string
	day                int64
	size               int64
	first, last, count uint64
	oldest, latest     int64
}
type Store struct {
	dir, id                 string
	auth                    *authlog.Store
	cfg                     atomic.Pointer[Settings]
	queue                   chan []byte
	buffered                atomic.Int64
	dropped                 atomic.Uint64
	firstDrop               atomic.Int64
	generation              atomic.Uint64
	gapStart, gapEnd        atomic.Int64
	recoveryRequired        bool
	partial, failed, closed atomic.Bool
	free                    atomic.Int64
	mu                      sync.RWMutex
	db                      *bolt.DB
	lock                    *bolt.DB
	segments                []segment
	seq                     uint64
	extra                   int64
	done                    chan struct{}
	cancel                  context.CancelFunc
	wake                    chan struct{}
}

func Open(parent context.Context, dir string, c Settings, auth *authlog.Store) (*Store, error) {
	if !c.Valid() {
		return nil, errors.New("invalid audit policy")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	for _, p := range []string{dir, filepath.Dir(dir)} {
		if st, err := os.Lstat(p); err != nil || !st.IsDir() {
			return nil, errors.New("invalid audit path")
		}
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, auth: auth, queue: make(chan []byte, 2048), done: make(chan struct{}), wake: make(chan struct{}, 1)}
	s.cfg.Store(&c)
	lockPath := filepath.Join(dir, "journal.meta")
	if info, err := os.Lstat(lockPath); err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("invalid audit metadata")
	}
	db, err := bolt.Open(lockPath, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	s.lock = db
	err = db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte("state"))
		if err != nil {
			return err
		}
		s.id = string(b.Get([]byte("id")))
		if s.id == "" {
			s.id = NewID()
			if err = b.Put([]byte("id"), []byte(s.id)); err != nil {
				return err
			}
		}
		if bounds := b.Get([]byte("gap")); len(bounds) == 16 {
			s.gapStart.Store(int64(decode(bounds[:8])))
			s.gapEnd.Store(int64(decode(bounds[8:])))
			s.partial.Store(true)
		}
		if b.Get([]byte("open")) != nil {
			s.markGap(time.Now().Unix())
		}
		s.seq = b.Sequence()
		return b.Put([]byte("open"), []byte{1})
	})
	if err == nil {
		err = s.load()
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	go s.run(ctx)
	return s, nil
}
func (s *Store) StoreID() string    { return s.id }
func (s *Store) Settings() Settings { return *s.cfg.Load() }
func (s *Store) Apply(c Settings) {
	s.cfg.Store(&c)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *Store) Status() Status {
	c := s.cfg.Load()
	st := Status{Recording: c.Enabled && !s.failed.Load() && !s.closed.Load(), Partial: s.partial.Load(), Buffered: len(s.queue), Dropped: s.dropped.Load(), FreeBytes: s.free.Load(), StartedAt: c.StartedAt}
	if st.Partial {
		st.Message = "Some audit events may be missing. Check storage and the dropped event count."
	}
	if s.failed.Load() {
		st.Message = "Audit storage unavailable or below its free space reserve."
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.recoveryRequired {
		st.Message = "Journal recovery required. Inspect unreadable or overlapping segments before resuming writes."
	}
	st.UsedBytes = s.extra
	for _, p := range s.segments {
		st.UsedBytes += p.size
		st.Count += p.count
		if p.count > 0 && st.Oldest == 0 {
			st.Oldest = p.oldest
		}
		st.LastWrite = max(st.LastWrite, p.latest)
	}
	return st
}
func (s *Store) Close() {
	active.CompareAndSwap(s, nil)
	s.cancel()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		slog.Warn("audit shutdown exceeded five seconds")
	}
}
func (s *Store) Record(e Event) {
	if !s.cfg.Load().captures(e.Category) {
		return
	}
	s.enqueue(e)
}
func (s *Store) enqueue(e Event) {
	if s.closed.Load() {
		return
	}
	data := e.encode()
	important := e.Category == "resource" || e.Category == "audit" || e.Category == "security" || e.Category == "settings"
	maxCount, maxBytes := 1536, int64(3*MiB)
	if important {
		maxCount, maxBytes = cap(s.queue), 4*MiB
	}
	n := int64(len(data))
	if s.buffered.Add(n) <= maxBytes && len(data) > 0 && len(s.queue) < maxCount {
		select {
		case s.queue <- data:
			return
		default:
		}
	}
	s.buffered.Add(-n)
	s.drop(1)
}
func (s *Store) markGap(at int64) {
	s.partial.Store(true)
	s.gapStart.CompareAndSwap(0, at)
	s.gapEnd.Store(at)
}
func (s *Store) drop(n int) {
	s.markGap(time.Now().Unix())
	s.dropped.Add(uint64(n))
	s.firstDrop.CompareAndSwap(0, time.Now().Unix())
}
func (s *Store) run(ctx context.Context) {
	defer close(s.done)
	defer func() {
		s.mu.Lock()
		if s.db != nil {
			s.db.Close()
			s.db = nil
		}
		s.mu.Unlock()
		_ = s.lock.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket([]byte("state"))
			if s.partial.Load() {
				if err := b.Put([]byte("gap"), append(key(uint64(s.gapStart.Load())), key(uint64(s.gapEnd.Load()))...)); err != nil {
					return err
				}
			}
			return b.Delete([]byte("open"))
		})
		s.lock.Close()
	}()
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	cleanup := time.NewTicker(time.Minute)
	defer cleanup.Stop()
	var batch [][]byte
	add := func(data []byte) { s.buffered.Add(-int64(len(data))); batch = append(batch, data) }
	flush := func() {
		if len(batch) == 0 {
			return
		}
		now := time.Now().UTC()
		gap := s.firstDrop.Swap(0)
		if gap > 0 {
			e := Event{Category: "audit", Action: "audit.gap", Actor: Actor{Type: "system"}, Result: "failed", ReasonCode: "events_dropped", Changes: map[string]Change{"droppedTotal": {Before: fmt.Sprint(gap), After: fmt.Sprint(s.dropped.Load())}}}
			batch = append(batch, e.encode())
		}
		if err := s.write(now, batch); err != nil {
			if gap > 0 {
				s.firstDrop.CompareAndSwap(0, gap)
				batch = batch[:len(batch)-1]
			}
			s.drop(len(batch))
			if !s.failed.Swap(true) {
				slog.Warn("audit journal write failed; check available space and file permissions")
			}
		} else {
			s.failed.Store(false)
		}
		batch = nil
	}
	s.prune()
	for {
		select {
		case <-ctx.Done():
			s.closed.Store(true)
			for len(s.queue) > 0 {
				add(<-s.queue)
				if len(batch) >= 64 {
					flush()
				}
			}
			flush()
			return
		case <-s.wake:
			s.prune()
		case <-cleanup.C:
			s.prune()
		case data := <-s.queue:
			add(data)
			if len(batch) >= 64 {
				flush()
			}
		case <-timer.C:
			flush()
		}
	}
}
func (s *Store) load() error {
	files, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, entry := range files {
		if !strings.HasSuffix(entry.Name(), ".bolt") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("invalid audit segment")
		}
		var day int64
		var first uint64
		if _, err = fmt.Sscanf(entry.Name(), "%d-%d.bolt", &day, &first); err != nil || entry.Name() != segmentName(day, first) {
			s.extra += info.Size()
			continue
		}
		if info.Size() == 0 {
			// The process stopped between creating the file and initializing it.
			_ = os.Remove(filesystem.JoinPaths(s.dir, entry.Name()))
			continue
		}
		seg := segment{name: entry.Name(), day: day, first: first, size: info.Size()}
		err = s.view(seg, func(tx *bolt.Tx) error {
			// The first batch creates the buckets. A file without any stopped
			// before that commit and holds nothing.
			if k, _ := tx.Cursor().First(); k == nil {
				return nil
			}
			b := tx.Bucket(rows)
			if b == nil || tx.Bucket(index) == nil {
				return errors.New("invalid segment")
			}
			k, v := b.Cursor().First()
			if k == nil {
				return nil
			}
			var e Event
			if len(k) != 8 || decode(k) != first || json.Unmarshal(v, &e) != nil {
				return errors.New("invalid first event")
			}
			seg.oldest = e.RecordedAt
			k, v = b.Cursor().Last()
			if len(k) != 8 || json.Unmarshal(v, &e) != nil {
				return errors.New("invalid last event")
			}
			seg.latest = e.RecordedAt
			seg.last = decode(k)
			if first == 0 || seg.last < first {
				return errors.New("invalid journal range")
			}
			seg.count = seg.last - first + 1
			return nil
		})
		if err != nil {
			s.recoveryRequired = true
			s.failed.Store(true)
			s.markGap(time.Now().Unix())
			s.extra += info.Size()
			continue
		}
		if seg.count > 0 {
			s.segments = append(s.segments, seg)
			s.seq = max(s.seq, seg.last)
		} else {
			_ = os.Remove(filepath.Join(s.dir, seg.name))
		}
	}
	slices.SortFunc(s.segments, func(a, b segment) int {
		if a.first < b.first {
			return -1
		}
		if a.first > b.first {
			return 1
		}
		return 0
	})
	for i, p := range s.segments {
		if i > 0 && p.first != s.segments[i-1].last+1 {
			s.failed.Store(true)
			s.recoveryRequired = true
			s.markGap(time.Now().Unix())
		}
	}
	return nil
}
func (s *Store) Generation(source string) uint64 {
	if source == "authentication" && s.auth != nil {
		return s.auth.Generation()
	}
	return s.generation.Load()
}
