package audit

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/portainer/portainer/api/authlog"
	bolt "go.etcd.io/bbolt"
)

const writeReserve = 8 * MiB

var rows = []byte("rows")
var index = []byte("index")
var errSpace = errors.New("insufficient audit storage")

func key(seq uint64) []byte                      { return binary.BigEndian.AppendUint64(nil, seq) }
func decode(k []byte) uint64                     { return binary.BigEndian.Uint64(k) }
func segmentName(day int64, first uint64) string { return fmt.Sprintf("%08d-%020d.bolt", day, first) }

func SpaceOK(path string, minMiB int64) bool {
	free, total := disk(path)
	return free >= max(minMiB*MiB, total/20)
}

// DiskNearlyFull reports whether path has less than mib free. A disk that cannot
// be measured is not reported as full: the write itself still fails safely.
func DiskNearlyFull(path string, mib int64) bool {
	free, total := disk(path)
	return total > 0 && free < mib*MiB
}
func (s *Store) spaceOK(reserve int64) bool {
	free, total := disk(s.dir)
	s.free.Store(free)
	return free >= max(s.cfg.Load().MinFreeMiB*MiB, total/20)+reserve
}

// Caller holds the segment lease (RLock) for the short duration of this
// transaction. No socket writes, user callbacks or CSV streaming here.
func (s *Store) view(p segment, fn func(*bolt.Tx) error) (err error) {
	// A damaged on-disk bbolt page must not prevent the control plane starting.
	defer func() {
		if recover() != nil {
			err = errors.New("unreadable audit segment")
		}
	}()
	if s.db != nil && s.segments[len(s.segments)-1].name == p.name {
		return s.db.View(fn)
	}
	path := filepath.Join(s.dir, p.name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("audit segment unavailable")
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{ReadOnly: true, Timeout: 100 * time.Millisecond})
	if err != nil {
		return err
	}
	defer db.Close()
	return db.View(fn)
}

func (s *Store) seal() error {
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

func (s *Store) write(now time.Time, batch [][]byte) error {
	// Keep space for bbolt's page splits and metadata. The live file's size
	// includes preallocated pages, not merely the encoded JSON size.
	if s.recoveryRequired {
		return errors.New("journal recovery required")
	}
	const reserve = writeReserve
	if !s.spaceOK(reserve) {
		return errSpace
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	day := now.Unix() / 86400
	if s.db != nil {
		p := s.segments[len(s.segments)-1]
		if p.day != day || p.size >= 64*MiB {
			if err := s.seal(); err != nil {
				return err
			}
		}
	}
	if err := s.cleanup(now, reserve); err != nil {
		return err
	}
	if s.db == nil {
		p := segment{name: segmentName(day, s.seq+1), day: day, first: s.seq + 1}
		path := filepath.Join(s.dir, p.name)
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		file.Close()
		db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
		if err != nil {
			_ = os.Remove(path)
			return err
		}
		db.AllocSize = MiB
		s.db = db
		s.segments = append(s.segments, p)
	}
	p := &s.segments[len(s.segments)-1]
	err := s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(rows)
		if err != nil {
			return err
		}
		ix, err := tx.CreateBucketIfNotExists(index)
		if err != nil {
			return err
		}
		for i, data := range batch {
			var e Event
			if err := json.Unmarshal(data, &e); err != nil {
				return err
			}
			seq := s.seq + uint64(i) + 1
			if err := b.Put(key(seq), data); err != nil {
				return err
			}
			fields := []string{"i" + e.ID, "a" + e.Action}
			if e.CorrelationID != "" {
				fields = append(fields, "c"+e.CorrelationID)
			}
			if e.Actor.ID > 0 {
				fields = append(fields, "u"+strconv.Itoa(e.Actor.ID))
			}
			if e.EnvironmentID > 0 {
				fields = append(fields, "e"+strconv.Itoa(e.EnvironmentID))
			}
			if e.TargetID != "" {
				fields = append(fields, "t"+e.TargetID)
			}
			if e.StackID > 0 {
				fields = append(fields, "s"+strconv.Itoa(e.StackID))
			}
			if e.ContainerID != "" {
				fields = append(fields, "d"+e.ContainerID)
			}
			for _, v := range fields {
				if err := ix.Put(binary.BigEndian.AppendUint64([]byte(v+"\x00"), seq), nil); err != nil {
					return err
				}
			}
		}
		return nil
	})
	info, statErr := os.Stat(s.db.Path())
	if statErr == nil {
		p.size = info.Size()
	}
	if err != nil {
		if p.count == 0 {
			// Nothing was committed: leave no half-made segment behind.
			path := s.db.Path()
			_ = s.seal()
			_ = os.Remove(path)
			s.segments = s.segments[:len(s.segments)-1]
		}
		return err
	}
	s.seq += uint64(len(batch))
	p.last = s.seq
	p.count += uint64(len(batch))
	if p.oldest == 0 {
		p.oldest = now.Unix()
	}
	p.latest = now.Unix()
	if statErr != nil {
		s.markGap(time.Now().Unix())
		p.size = 64 * MiB
	}
	return nil
}
func (s *Store) prune() {
	if s.recoveryRequired {
		return
	}
	if !s.spaceOK(0) {
		s.failed.Store(true)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if s.db != nil && s.segments[len(s.segments)-1].day != now.Unix()/86400 {
		_ = s.seal()
	}
	s.expireGaps(now, s.cfg.Load().ActivityDays)
	if err := s.cleanup(now, writeReserve); err != nil {
		s.failed.Store(true)
		s.markGap(time.Now().Unix())
	}
}

// Retention is expressed in UTC calendar days. Only closed, known files are
// eligible. Never prune to satisfy another store's space needs.
func (s *Store) candidates(c Settings, now time.Time, reserve int64) (int, bool) {
	used := s.extra + reserve
	for _, p := range s.segments {
		used += p.size
	}
	n := 0
	for i, p := range s.segments {
		if used <= c.QuotaMiB*MiB && p.day > now.Unix()/86400-int64(c.ActivityDays) {
			break
		}
		if i == len(s.segments)-1 && s.db != nil {
			break
		}
		n++
		used -= p.size
	}
	return n, used <= c.QuotaMiB*MiB
}

func (s *Store) cleanup(now time.Time, reserve int64) error {
	n, enough := s.candidates(*s.cfg.Load(), now, reserve)
	if n > 0 {
		// Preserve monotonic sequence even if expiry deletes the last segment.
		if err := s.lock.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("state")).SetSequence(s.seq) }); err != nil {
			return err
		}
		for range n {
			if err := os.Remove(filepath.Join(s.dir, s.segments[0].name)); err != nil {
				return err
			}
			s.segments = s.segments[1:]
			s.generation.Add(1)
		}
	}
	if !enough {
		return errSpace
	}
	return nil
}

type Preview struct {
	Token       string `json:"token"`
	Files       int    `json:"files"`
	Count       uint64 `json:"count"`
	Bytes       int64  `json:"bytes"`
	Unsent      uint64 `json:"unsent"`
	Unknown     bool   `json:"unknown"`
	Fingerprint string `json:"-"`
}

func (s *Store) Preview(c Settings, checkpoint func(string, string) uint64) (Preview, error) {
	var out Preview
	var files strings.Builder
	old := s.Settings()
	s.mu.RLock()
	n, _ := s.candidates(c, time.Now(), writeReserve)
	parts := append([]segment(nil), s.segments[:n]...)
	s.mu.RUnlock()
	for _, p := range parts {
		out.Files++
		out.Count += p.count
		out.Bytes += p.size
		files.WriteString(p.name)
		for _, d := range old.Destinations {
			if len(d.Categories) == 0 {
				continue
			}
			through := checkpoint(d.ID, "activity")
			if through < p.last {
				out.Unsent += p.last - max(p.first-1, through)
				out.Unknown = true // conservatively includes events outside destination filters
			}
		}
	}
	if c.AuthenticationDays < old.AuthenticationDays && s.auth != nil {
		days, err := s.auth.Files()
		if err != nil {
			return out, err
		}
		cutoff := time.Now().UTC().AddDate(0, 0, 1-c.AuthenticationDays).Format("2006-01-02")
		for _, day := range days {
			if day.Name[:10] >= cutoff {
				continue
			}
			out.Files++
			out.Bytes += day.Size
			files.WriteString(day.Name)
			out.Unknown = true
		}
	}
	out.Fingerprint = files.String()
	return out, nil
}

// Estimate returns an upper bound before time, category and scope filters.
func (s *Store) Estimate(from, to int64, authentication bool) Preview {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := Preview{Unknown: true}
	for _, v := range s.segments {
		if v.day >= from/86400 && v.day <= (to-1)/86400 {
			p.Files++
			p.Count += v.count
			p.Bytes += v.size
		}
	}
	if authentication && s.auth != nil {
		if days, err := s.auth.Files(); err == nil {
			for _, day := range days {
				if day.Start >= authlog.DayStart(from) && day.Start < authlog.DayStart(to-1+86400) {
					p.Files++
					p.Bytes += day.Size
				}
			}
		}
	}
	return p
}
