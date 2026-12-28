package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/portainer/portainer/api/authlog"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
)

func testSettings() Settings { c := Defaults(); c.Enabled = true; return c }

func TestJournalReloadQueryRetentionAndReplay(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	c := testSettings()
	s, err := Open(ctx, dir, c, nil)
	require.NoError(t, err)
	now := time.Now()
	// A sealed segment two days old, followed by current activity.
	yesterday := now.Add(-48 * time.Hour)
	old := Event{Category: "stack", Action: "stack.deploy", Actor: Actor{ID: 7}, Timestamp: yesterday.Unix()}
	require.NoError(t, s.write(yesterday, [][]byte{old.encode()}))
	id := s.StoreID()
	for i := 0; i < 250; i++ {
		s.Record(Event{Category: "stack", Action: "stack.deploy", Actor: Actor{ID: i % 3}, EnvironmentID: 5, TargetName: "no-longer-exists", StackID: 11, CorrelationID: fmt.Sprint(i % 2)})
	}
	s.Close()
	s, err = Open(ctx, dir, c, nil)
	require.NoError(t, err)
	defer s.Close()
	require.Equal(t, id, s.StoreID())
	require.Equal(t, uint64(251), s.Tail("activity"))
	for _, q := range []Filter{{StackID: 11}, {EnvironmentID: 5}, {ActorID: 1}, {Action: "stack.deploy"}, {CorrelationID: "1"}, {Q: "LONGER"}} {
		page, err := s.Query(ctx, q, 251, 10)
		require.NoError(t, err)
		require.Len(t, page.Items, 10)
		next, err := s.Query(ctx, q, page.Next, 10)
		require.NoError(t, err)
		require.Len(t, next.Items, 10)
		require.Greater(t, page.Items[9].Seq, next.Items[0].Seq)
		e, err := s.Query(ctx, Filter{ID: next.Items[1].ID}, 251, 1)
		require.NoError(t, err)
		require.Len(t, e.Items, 1)
		require.Equal(t, next.Items[1].ID, e.Items[0].ID)
	}
	c.ActivityDays = 1
	c.Destinations = []Destination{{ID: "only", Categories: []string{"stack"}}}
	s.Apply(c)
	require.Eventually(t, func() bool { return s.Status().Count == 250 }, 3*time.Second, 10*time.Millisecond)
	rows, gap, err := s.VectorBatch(ctx, "activity", 0, 10)
	require.NoError(t, err)
	require.True(t, gap)
	require.Equal(t, uint64(2), rows[0].Seq)
	rows, gap, err = s.VectorBatch(ctx, "activity", 1, 10)
	require.NoError(t, err)
	require.False(t, gap)
	require.Len(t, rows, 10)
}
func TestBoundedEventsAndWriterBackpressure(t *testing.T) {
	c := testSettings()
	s := &Store{queue: make(chan []byte, 2048)}
	s.cfg.Store(&c)
	for range 3000 {
		s.Record(Event{Category: "container", TargetName: strings.Repeat("a", 500)})
	}
	require.LessOrEqual(t, len(s.queue), 1536)
	require.LessOrEqual(t, s.buffered.Load(), int64(3*MiB))
	require.Positive(t, s.dropped.Load())
	prev := len(s.queue)
	s.Record(Event{Category: "resource"})
	require.Equal(t, prev+1, len(s.queue))
	event := Event{Actor: Actor{Name: strings.Repeat("x", 600)}, Origin: "bad-host", Category: "security", Changes: map[string]Change{"token": {Before: "secret-value"}, "password": {After: "secret-value"}}}
	b := event.encode()
	require.LessOrEqual(t, len(b), 4096)
	require.True(t, json.Valid(b))
	require.NotContains(t, string(b), "secret-value")
	require.NotContains(t, string(b), "bad-host")
	require.True(t, event.Truncated)
}

func TestJournalLowSpaceAndRecovery(t *testing.T) {
	c := testSettings()
	s, err := Open(t.Context(), t.TempDir(), c, nil)
	require.NoError(t, err)
	defer s.Close()
	c.MinFreeMiB = math.MaxInt32
	s.Apply(c)
	s.Record(Event{Category: "audit"})
	require.Eventually(t, func() bool { return s.Status().Dropped > 0 }, 3*time.Second, time.Millisecond*25)
	c.MinFreeMiB = 1024
	s.Apply(c)
	s.Record(Event{Category: "audit"})
	require.Eventually(t, func() bool { return s.Status().Count == 2 }, 3*time.Second, time.Millisecond*25)
	page, err := s.Query(t.Context(), Filter{Action: "audit.gap"}, s.Tail("activity"), 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
}
func TestAuthenticationCursorAndReplay(t *testing.T) {
	dir := t.TempDir()
	auth := authlog.NewStore(dir)
	s, err := Open(t.Context(), filepath.Join(dir, "audit"), testSettings(), auth)
	require.NoError(t, err)
	defer s.Close()
	for i := range 350 {
		require.NoError(t, auth.Append(authlog.Event{Username: strings.Repeat("x", 280), ID: fmt.Sprint(i), Type: authlog.Success, StatusCode: 200, Timestamp: time.Now().Add(-time.Duration(349-i) * time.Hour).Unix()}))
	}
	cursor := s.Tail("authentication")
	for expected := 349; expected >= 0; {
		page, err := s.Query(t.Context(), Filter{Source: "authentication"}, cursor, 19)
		require.NoError(t, err)
		require.False(t, page.Partial)
		require.NotEmpty(t, page.Items)
		for _, e := range page.Items {
			require.Equal(t, fmt.Sprint(expected), e.ID)
			expected--
		}
		cursor = page.Next
	}
	require.Zero(t, cursor)
	data, gap, err := s.VectorBatch(t.Context(), "authentication", 0, 30)
	require.NoError(t, err)
	require.False(t, gap)
	require.Len(t, data, 30)
	data, gap, err = s.VectorBatch(t.Context(), "authentication", data[29].Seq, 30)
	require.NoError(t, err)
	require.False(t, gap)
	require.Equal(t, "30", data[0].ID)
}

func TestJournalConcurrentWritersAndReaders(t *testing.T) {
	s, err := Open(t.Context(), t.TempDir(), testSettings(), nil)
	require.NoError(t, err)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			for range 100 {
				if i%2 == 0 {
					s.Record(Event{Category: "stack", Action: "create"})
				} else {
					_, _ = s.Query(t.Context(), Filter{}, s.Tail("activity"), 25)
				}
			}
		})
	}
	wg.Wait()
	s.Close()
	require.Equal(t, uint64(300), s.Tail("activity"))
}

func TestAuditMillionRows(t *testing.T) {
	if os.Getenv("PORTAINER_AUDIT_LOAD_TEST") != "1" {
		t.Skip("opt-in isolated storage load test")
	}
	c := testSettings()
	c.QuotaMiB = 4096
	// Preload ordered rows and the actor index in sealed segments. Measure
	// lookups on a reopened store independently of ingestion throughput.
	dir := t.TempDir()
	now := time.Now().UTC()
	for part := range 20 {
		first := uint64(part*50000) + 1
		db, err := bolt.Open(filepath.Join(dir, segmentName(now.Unix()/86400, first)), 0600, nil)
		require.NoError(t, err)
		for chunk := range 10 {
			err = db.Update(func(tx *bolt.Tx) error {
				b, err := tx.CreateBucketIfNotExists(rows)
				if err != nil {
					return err
				}
				ix, err := tx.CreateBucketIfNotExists(index)
				if err != nil {
					return err
				}
				for i := range 5000 {
					seq := first + uint64(chunk*5000+i)
					actor := int(seq%64) + 1
					event := Event{ID: fmt.Sprintf("%032x", seq), SchemaVersion: 1, Timestamp: now.Unix(), RecordedAt: now.Unix(), Category: "deployment", Action: "stack.deploy", Actor: Actor{ID: actor, Type: "user", Name: "test"}, EnvironmentID: i%2 + 1, StackID: i + 1, TargetID: "synthetic", TargetName: "example", Result: "succeeded"}
					data, err := json.Marshal(event)
					if err != nil {
						return err
					}
					if err = b.Put(key(seq), data); err != nil {
						return err
					}
					if err = ix.Put(binaryKey([]byte(fmt.Sprintf("u%d\x00", actor)), seq), nil); err != nil {
						return err
					}
				}
				return nil
			})
			require.NoError(t, err)
		}
		require.NoError(t, db.Close())
	}
	s, err := Open(t.Context(), dir, c, nil)
	require.NoError(t, err)
	defer s.Close()
	require.Equal(t, uint64(1000000), s.Status().Count)
	t.Log("fixture setup", time.Since(now), "storage MiB", s.Status().UsedBytes/MiB)
	var measurements []time.Duration
	for i := range 100 {
		start := time.Now()
		page, err := s.Query(context.Background(), Filter{ActorID: i%64 + 1}, s.Tail("activity"), 25)
		require.NoError(t, err)
		require.Len(t, page.Items, 25)
		measurements = append(measurements, time.Since(start))
	}
	slices.Sort(measurements)
	t.Log("indexed p95", measurements[94])
	require.Less(t, measurements[94], 500*time.Millisecond)
}
func BenchmarkAuditEnqueue(b *testing.B) {
	cfg := testSettings()
	s := &Store{queue: make(chan []byte, 2048)}
	s.cfg.Store(&cfg)
	b.ReportAllocs()
	for b.Loop() {
		s.Record(Event{Category: "container", Action: "container.start", Result: "succeeded", Actor: Actor{ID: 1, Name: "tester", Type: "user"}})
		s.buffered.Add(-int64(len(<-s.queue)))
	}
}

func TestRetentionSnapshotAndRecovery(t *testing.T) {
	dir := t.TempDir()
	cfg := testSettings()
	store, err := Open(t.Context(), dir, cfg, nil)
	require.NoError(t, err)
	now := time.Now()
	for i := 2; i >= 0; i-- {
		e := Event{Category: "stack", Action: "test"}
		require.NoError(t, store.write(now.AddDate(0, 0, -i), [][]byte{e.encode()}))
	}
	prev := store.Generation("activity")
	cfg.ActivityDays = 2
	preview, err := store.Preview(cfg, func(string, string) uint64 { return 0 })
	require.NoError(t, err)
	require.Equal(t, 1, preview.Files)
	store.Apply(cfg)
	require.Eventually(t, func() bool { return store.Generation("activity") != prev }, 3*time.Second, time.Millisecond*25)
	store.Close()
	names, err := filepath.Glob(filepath.Join(dir, "*.bolt"))
	require.NoError(t, err)
	require.Len(t, names, 2)
	require.NoError(t, os.WriteFile(names[1], []byte("bad page"), 0600))
	recovered, err := Open(t.Context(), dir, cfg, nil)
	require.NoError(t, err)
	defer recovered.Close()
	require.False(t, recovered.Status().Recording)
	require.True(t, recovered.Status().Partial)
	require.Error(t, recovered.write(now, [][]byte{[]byte("{}")}))
	require.FileExists(t, names[1])
}
func TestJournalDryRunAccountsForReserve(t *testing.T) {
	cfg := testSettings()
	s := &Store{segments: []segment{{first: 1, last: 100, day: time.Now().Unix() / 86400, size: 64 * MiB}, {first: 101, last: 201, day: time.Now().Unix() / 86400, size: 190 * MiB}}}
	s.cfg.Store(&cfg)
	cfg.QuotaMiB = 256
	p, err := s.Preview(cfg, nil)
	require.NoError(t, err)
	require.Equal(t, 1, p.Files)
}
func TestAuditDroppedWindowDoesNotBlockNewerExports(t *testing.T) {
	s, err := Open(t.Context(), t.TempDir(), testSettings(), nil)
	require.NoError(t, err)
	defer s.Close()
	s.markGap(time.Now().AddDate(0, 0, -3).Unix())
	old, err := s.Query(t.Context(), Filter{}, 1, 25)
	require.NoError(t, err)
	require.True(t, old.SourceStatus.Partial)
	page, err := s.Query(t.Context(), Filter{From: time.Now().AddDate(0, 0, -1).Unix()}, 1, 25)
	require.NoError(t, err)
	require.False(t, page.SourceStatus.Partial)
}

func TestJournalRecoversFromSegmentsThatNeverCommitted(t *testing.T) {
	// A process that stops while starting a segment leaves one of these.
	for name, create := range map[string]func(t *testing.T, path string){
		"empty file": func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, nil, 0600))
		},
		"database without buckets": func(t *testing.T, path string) {
			db, err := bolt.Open(path, 0600, nil)
			require.NoError(t, err)
			require.NoError(t, db.Close())
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			now := time.Now()
			s, err := Open(t.Context(), dir, testSettings(), nil)
			require.NoError(t, err)
			e := Event{Category: "stack", Action: "before"}
			require.NoError(t, s.write(now, [][]byte{e.encode()}))
			s.Close()
			half := filesystem.JoinPaths(dir, segmentName(now.Unix()/86400, 2))
			create(t, half)

			s, err = Open(t.Context(), dir, testSettings(), nil)
			require.NoError(t, err)
			defer s.Close()
			require.NoFileExists(t, half)
			require.True(t, s.Status().Recording)
			require.False(t, s.Status().Partial)
			s.Record(Event{Category: "stack", Action: "after"})
			require.Eventually(t, func() bool { return s.Status().Count == 2 }, 3*time.Second, 25*time.Millisecond)
		})
	}
}

func TestJournalDiscardsSegmentWhoseFirstWriteFailed(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(t.Context(), dir, testSettings(), nil)
	require.NoError(t, err)
	now := time.Now()
	require.Error(t, s.write(now.AddDate(0, 0, -1), [][]byte{[]byte("not an event")}))
	names, err := filepath.Glob(filesystem.JoinPaths(dir, "*.bolt"))
	require.NoError(t, err)
	require.Empty(t, names)
	e := Event{Category: "stack", Action: "next day"}
	require.NoError(t, s.write(now, [][]byte{e.encode()}))
	s.Close()

	s, err = Open(t.Context(), dir, testSettings(), nil)
	require.NoError(t, err)
	defer s.Close()
	require.True(t, s.Status().Recording)
	require.Equal(t, uint64(1), s.Status().Count)
}

func TestJournalReportsAGapOnlyAfterAnUncleanStop(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(t.Context(), dir, testSettings(), nil)
	require.NoError(t, err)
	Activate(s)
	Record(Event{Category: "stack", Action: "create"})
	Shutdown()

	s, err = Open(t.Context(), dir, testSettings(), nil)
	require.NoError(t, err)
	require.False(t, s.Status().Partial)
	require.Equal(t, uint64(1), s.Status().Count)
	s.Close()

	// The marker a killed process leaves in place.
	db, err := bolt.Open(filesystem.JoinPaths(dir, "journal.meta"), 0600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("state")).Put([]byte("open"), []byte{1}) }))
	require.NoError(t, db.Close())

	s, err = Open(t.Context(), dir, testSettings(), nil)
	require.NoError(t, err)
	defer s.Close()
	require.True(t, s.Status().Partial)
}

func TestJournalGapsStaySeparateAndExpire(t *testing.T) {
	dir := t.TempDir()
	c := testSettings()
	now := time.Now().Unix()
	day := int64(86400)
	s, err := Open(t.Context(), dir, c, nil)
	require.NoError(t, err)
	s.markGap(now - 300*day) // past the 30 days of retention
	s.markGap(now - 20*day)
	s.markGap(now)
	partial := func(s *Store, from, to int64) bool {
		page, err := s.Query(t.Context(), Filter{From: from, To: to}, 1, 1)
		require.NoError(t, err)
		return page.SourceStatus.Partial
	}
	require.False(t, partial(s, now-12*day, now-8*day), "clean days between two losses")
	require.True(t, partial(s, now-21*day, now-19*day))
	s.Close()

	s, err = Open(t.Context(), dir, c, nil)
	require.NoError(t, err)
	defer s.Close()
	require.Eventually(t, func() bool { return !partial(s, now-301*day, now-299*day) }, 3*time.Second, 25*time.Millisecond)
	require.False(t, partial(s, now-12*day, now-8*day))
	require.True(t, partial(s, now-21*day, now-19*day))
	require.True(t, partial(s, now-day, now+day))

	c.ActivityDays = 1
	s.Apply(c)
	require.Eventually(t, func() bool { return !partial(s, now-21*day, now-19*day) }, 3*time.Second, 25*time.Millisecond)
	require.True(t, s.Status().Partial, "today's loss is still within retention")
}

func TestJournalGapListIsBounded(t *testing.T) {
	s := &Store{}
	for i := range int64(3 * maxGaps) {
		s.markGap(i * 10 * gapJoinSeconds)
	}
	require.Len(t, s.gaps, maxGaps)
	require.True(t, s.hasGap(0, 1), "merging must not forget the oldest loss")
	require.Equal(t, s.gaps, decodeGaps(s.encodeGaps()))
}
