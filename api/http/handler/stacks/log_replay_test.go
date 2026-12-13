package stacks

import (
	"context"
	"testing"
	"time"

	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestCollectorReplayWindow(t *testing.T) {
	r := logRoute{}
	r.record(3)
	r.record(6)
	r.record(6)
	require.Equal(t, logexport.ReplayCursor{At: 6, Count: 2}, r.cursor)
	w := replayWindow{cursor: r.cursor, until: 9}
	// Keep the third event at 6 and both at 7. Exclude Vector's boundary.
	var kept []int64
	for _, at := range []int64{5, 6, 6, 6, 7, 7, 9, 10} {
		ok, err := w.include(at)
		require.NoError(t, err)
		if ok {
			kept = append(kept, at)
		}
	}
	require.Equal(t, []int64{6, 7, 7}, kept)
	_, err := w.include(6)
	require.ErrorIs(t, err, logexport.ErrConflict)
	truncated := replayWindow{cursor: r.cursor, until: 9}
	_, err = truncated.include(7)
	require.ErrorIs(t, err, logexport.ErrConflict)
	r.record(4)
	require.True(t, r.unordered)
	a := exportTarget{rule: logexport.Rule{ID: "same", EnabledAt: 1}, replica: logReplica{ID: "a"}}
	b := a
	b.replica.ID = "b"
	require.NotEqual(t, replayKey(a), replayKey(b))
	b = a
	b.rule.EnabledAt++
	require.NotEqual(t, replayKey(a), replayKey(b))
	batch := replayBatch{segments: map[string][]byte{}, size: logexport.MaxJobBytes - 1}
	require.NoError(t, batch.append("a", []byte("1")))
	require.ErrorIs(t, batch.append("b", []byte("2")), logexport.ErrLimit)
	require.Equal(t, 1, batch.rows)
}

func TestFeedReplayWaitsForWriter(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &logRoute{queue: make(chan logexport.Event, 1), done: make(chan struct{})}
	r.target.rule.Definition.Stream = "both"
	f := logFeed{ctx: ctx, routes: map[string]*logRoute{"a": r}, backlogUntil: time.Unix(50, 0)}
	rt := &logRuntime{status: map[string]runtimeStatus{}}
	first := logexport.Event{Time: time.Unix(1, 0), Message: "first"}
	next := logexport.Event{Time: time.Unix(2, 0), Message: "next"}
	require.NoError(t, f.distribute(rt, first))
	done := make(chan error, 1)
	go func() { done <- f.distribute(rt, next) }()
	select {
	case err := <-done:
		t.Fatalf("backlog returned while the queue was full: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	require.Equal(t, first, <-r.queue)
	require.NoError(t, <-done)
	require.Equal(t, next, <-r.queue)
	r.queue <- first
	close(r.done)
	require.ErrorIs(t, f.distribute(rt, next), logexport.ErrCollector)
	require.NoError(t, f.distribute(rt, logexport.Event{Time: f.backlogUntil}))
	require.EqualValues(t, 1, rt.status[""].Live.Dropped)
}

func TestCollectorReplayDeadline(t *testing.T) {
	s := collectorStatus{collectorRegistration: collectorRegistration{
		ReplayState: replayPending, Migration: localReview, CutoverAt: time.Now().Add(-time.Minute).UnixNano(),
	}}
	late := confirmRevision(s, "digest", "generation", 1, nil, false)
	require.False(t, late.ReplayReady)
	s.CutoverAt = time.Now().Add(time.Minute).UnixNano()
	early := confirmRevision(s, "digest", "generation", 1, nil, false)
	require.True(t, early.ReplayReady)
	early.CutoverAt = late.CutoverAt
	retry := confirmRevision(early, "digest", "generation", 2, nil, false)
	require.True(t, retry.ReplayReady)
	s.QuotaSuspended = true
	require.False(t, confirmRevision(s, "digest", "generation", 1, nil, false).ReplayReady)
}
