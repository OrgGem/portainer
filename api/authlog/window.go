package authlog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// The high bits select a UTC day, the low bits address the end of a complete
// JSON line. This index also works for existing files without reimporting them.
const dayShift = 40

func DayStart(unix int64) uint64 { return uint64(unix/86400) << dayShift }

func (s *Store) SetRetention(days int) error {
	if days < 1 || days > 365 {
		return errors.New("invalid authentication retention")
	}
	s.mu.Lock()
	s.days = days
	for name := range s.pendingPrune {
		date, _ := time.Parse("2006-01-02", name[:10])
		if !date.Before(s.retentionCutoff(time.Now())) {
			delete(s.pendingPrune, name)
		}
	}
	err := s.pruneLocked(time.Now())
	s.mu.Unlock()
	s.refreshTail()
	return err
}

type File struct {
	Name  string
	Start uint64
	Size  int64
}

func (s *Store) Files() ([]File, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var out []File
	for _, e := range entries {
		if !isLogFile(e.Name()) {
			continue
		}
		date, _ := time.Parse("2006-01-02", e.Name()[:10])
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() >= 1<<dayShift {
			return nil, errors.New("invalid authentication file")
		}
		out = append(out, File{e.Name(), DayStart(date.Unix()), info.Size()})
	}
	return out, nil
}

func (s *Store) Tail() uint64 { return s.tail.Load() }

// Directory and file metadata reads must not hold the authentication writer
// lock. A concurrent append or retention update wins over this snapshot.
func (s *Store) refreshTail() {
	generation := s.Generation()
	old := s.tail.Load()
	files, err := s.Files()
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := s.observeCutoffLocked(time.Now())
	if generation != s.generation {
		return
	}
	if err != nil {
		s.partial = true
		return
	}
	var tail uint64
	if len(files) > 0 {
		last := files[len(files)-1]
		if last.Start >= DayStart(max(0, cutoff.Unix())) {
			tail = last.Start + uint64(last.Size)
		}
	}
	s.tail.CompareAndSwap(old, tail)
}

// Visit leases a single daily file at a time. No writer lock is held while
// scanning, selecting or forwarding rows. Stop on false.
func (s *Store) Visit(ctx context.Context, after, through uint64, reverse bool, fn func(uint64, Event) bool) (SourceStatus, error) {
	s.mu.Lock()
	status := SourceStatus{Available: true, Partial: s.partial}
	cutoff := s.retentionCutoff(time.Now())
	s.mu.Unlock()
	files, err := s.Files()
	if err != nil {
		status.Available = false
		return status, err
	}
	if reverse {
		slices.Reverse(files)
	}
	for _, file := range files {
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
		if file.Start >= through || file.Start+uint64(file.Size) <= after || file.Start < DayStart(max(0, cutoff.Unix())) {
			continue
		}
		s.mu.Lock()
		f, err := os.Open(filepath.Join(s.dir, file.Name))
		if err == nil {
			if s.readers == nil {
				s.readers = map[string]int{}
			}
			s.readers[file.Name]++
		}
		s.mu.Unlock()
		if err != nil {
			status.Partial = true
			continue
		}
		start, end := int64(0), min(file.Size, int64(min(through-file.Start, 1<<dayShift)))
		if after > file.Start {
			start = int64(after - file.Start)
		}
		visit := func(offset int64, data []byte) bool {
			var row Event
			if json.Unmarshal(data, &row) != nil || !validEvent(row) {
				status.Partial = true
				return true
			}
			if row.RateLimited {
				status.Message = "Rate-limited requests are sampled globally."
			}
			return fn(file.Start+uint64(offset), row)
		}
		stopped, err := walkLines(ctx, f, start, end, reverse, visit)
		s.releaseSnapshot([]snapshotFile{{name: file.Name, handle: f}})
		if err != nil {
			status.Partial = true
			if ctx.Err() != nil {
				return status, ctx.Err()
			}
		}
		if stopped {
			break
		}
	}
	if status.Partial {
		status.Message = "Some authentication records may be missing or unreadable."
	}
	return status, nil
}

// Generation changes as soon as the set of retained UTC days changes, even
// before the scheduled prune runs. Appending to the active day never changes
// it. Tokens referring to a prior process are invalidated by the API key.
func (s *Store) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observeCutoffLocked(time.Now())
	return s.generation
}

func (s *Store) observeCutoffLocked(now time.Time) time.Time {
	cutoff := s.retentionCutoff(now)
	if s.generation == 0 || !cutoff.Equal(s.cutoff) {
		s.cutoff = cutoff
		s.generation++
	}
	return cutoff
}

// Keep a bounded set of offsets for rows returned to the UI. Only an ID and
// position are retained. Always re-read and verify the record from the still
// retained file. This cache is independent of the login writer lock.
type detailCache struct {
	mu        sync.Mutex
	positions [512]struct {
		id  string
		seq uint64
	}
	next int
}

func (s *Store) Remember(id string, seq uint64) {
	if id == "" || len(id) > 128 || seq == 0 {
		return
	}
	c := &s.lookup
	c.mu.Lock()
	c.positions[c.next].id = id
	c.positions[c.next].seq = seq
	c.next = (c.next + 1) % len(c.positions)
	c.mu.Unlock()
}

var errLookupIncomplete = errors.New("authentication lookup incomplete")

func (s *Store) ByID(ctx context.Context, id string) (Event, error) {
	if id == "" || len(id) > 128 {
		return Event{}, os.ErrNotExist
	}
	c := &s.lookup
	c.mu.Lock()
	var at uint64
	for _, entry := range c.positions {
		if entry.id == id {
			at = entry.seq
			break
		}
	}
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	after, through := uint64(0), s.Tail()
	if at != 0 {
		after = at >> dayShift << dayShift
		through = at
	}
	var result Event
	scanned := 0
	status, err := s.Visit(ctx, after, through, true, func(seq uint64, e Event) bool {
		scanned++
		if e.ID == id && (at == 0 || seq == at) {
			result = e
			return false
		}
		return at == 0 && scanned < 200000
	})
	if err != nil {
		return Event{}, err
	}
	if result.ID != "" {
		return result, nil
	}
	if status.Partial || !status.Available || scanned >= 200000 {
		return Event{}, errLookupIncomplete
	}
	return Event{}, os.ErrNotExist
}

func walkLines(ctx context.Context, f *os.File, start, end int64, reverse bool, visit func(int64, []byte) bool) (bool, error) {
	if end <= start {
		return false, nil
	}
	var damaged error
	if !reverse {
		base := start
		section := io.NewSectionReader(f, start, end-start)
		r := bufio.NewReader(section)
		for start < end {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			line, large, err := readLine(ctx, r)
			if err != nil {
				return false, io.ErrUnexpectedEOF
			}
			if large {
				// readLine consumes the entire malformed record without retaining it.
				// The next cursor still needs to include its actual byte length.
				pos, err := section.Seek(0, io.SeekCurrent)
				if err != nil {
					return false, err
				}
				start = base + pos - int64(r.Buffered())
				damaged = io.ErrUnexpectedEOF
				continue
			}
			start += int64(len(line))
			if !visit(start, line) {
				return true, damaged
			}
		}
		return false, damaged
	}

	// Scan delimiters backwards. A torn tail has no closing delimiter and is
	// ignored. A large damaged middle line costs only one fixed scan buffer,
	// regardless of its length. Re-read only valid rows crossing block boundaries.
	const block = 64 << 10
	buf := make([]byte, block)
	var crossing []byte
	var lineEnd int64
	for cursor := end; cursor > start; {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		base := max(start, cursor-block)
		data := buf[:cursor-base]
		if _, err := f.ReadAt(data, base); err != nil {
			return false, err
		}
		for pos := len(data); ; {
			i := bytes.LastIndexByte(data[:pos], '\n')
			if i < 0 && base != start {
				break
			}
			lineStart := base + int64(i+1)
			length := lineEnd - lineStart
			switch {
			case lineEnd == 0:
				if lineStart != end {
					damaged = io.ErrUnexpectedEOF
				}
			case length > 1<<20:
				damaged = io.ErrUnexpectedEOF
			default:
				var row []byte
				if lineEnd <= cursor {
					row = data[lineStart-base : lineEnd-base]
				} else {
					if int64(cap(crossing)) < length {
						crossing = make([]byte, length)
					}
					row = crossing[:length]
					if _, err := f.ReadAt(row, lineStart); err != nil {
						return false, err
					}
				}
				if !visit(lineEnd, row) {
					return true, damaged
				}
			}
			lineEnd = lineStart
			if i < 0 {
				break
			}
			pos = i
		}
		cursor = base
	}
	return false, damaged
}
