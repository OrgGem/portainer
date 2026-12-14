package stacks

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/stacks/logexport"
)

const (
	replayPending   = "Pending"
	replayComplete  = "Completed"
	replayUncertain = "Needs review"
)

// The delivery goroutine owns the cursor until drainLocal joins all workers.
// A cursor belongs to one rule activation and one physical Docker container.
func (r *logRoute) record(at int64) {
	if at < r.cursor.At {
		r.unordered = true
		return
	}
	if at != r.cursor.At {
		r.cursor = logexport.ReplayCursor{At: at}
	}
	r.cursor.Count++
}

func (rt *logRuntime) hasReaders(want int) bool {
	n := 0
	for _, f := range rt.active {
		if !ended(f.opened) || ended(f.done) {
			return false
		}
		for _, r := range f.routes {
			if ended(r.done) || r.target.writer != nil {
				return false
			}
			n++
		}
	}
	return n == want
}

func replayKey(t exportTarget) string {
	return fmt.Sprintf("%s/%d/%s", t.rule.ID, t.rule.EnabledAt, t.replica.ID)
}

// Docker Since is inclusive. Consume exactly the already processed prefix,
// even if multiple lines at this timestamp have identical text. Missing
// history or reordered input must not be reported as a successful replay.
type replayWindow struct {
	cursor      logexport.ReplayCursor
	until, last int64
}

func (w *replayWindow) include(at int64) (bool, error) {
	if at < w.cursor.At || at >= w.until {
		return false, nil
	}
	if at < w.last {
		return false, logexport.ErrConflict
	}
	w.last = at
	if w.cursor.Count > 0 {
		if at != w.cursor.At {
			return false, logexport.ErrConflict
		}
		w.cursor.Count--
		return false, nil
	}
	return true, nil
}

type replayBatch struct {
	segments   map[string][]byte
	rows, size int
}

func (b *replayBatch) append(path string, line []byte) error {
	if b.size+len(line) > logexport.MaxJobBytes {
		return logexport.ErrLimit
	}
	b.segments[path] = append(b.segments[path], line...)
	b.size += len(line)
	b.rows++
	return nil
}

func (h *Handler) replayRoute(ctx context.Context, t exportTarget, s collectorStatus, batch *replayBatch) error {
	key := replayKey(t)
	cursor, ok := s.ReplayCursors[key]
	if !ok || t.archive != nil || t.search != nil || cursor.At >= s.CutoverAt {
		return logexport.ErrConflict
	}
	// A quiet source need not rescan its entire log. We know there were no
	// accepted rows between its cursor and the beginning of the drain.
	floor := max(t.rule.EnabledAt, s.ReplayStarted-int64(2*time.Second))
	if cursor.At < floor {
		cursor = logexport.ReplayCursor{At: floor}
	}
	w := replayWindow{cursor: cursor, until: s.CutoverAt}
	suffix := ".replay-" + digestOf([]byte(fmt.Sprintf("%s/%d", key, s.CutoverAt))) + "." + strings.ToLower(t.rule.Definition.Format.Codec)
	err := h.streamLogs(ctx, t, time.Unix(0, cursor.At), time.Unix(0, s.CutoverAt), func(e logexport.Event) error {
		include, err := w.include(e.Time.UnixNano())
		if err != nil || !include {
			return err
		}
		line, err := t.rule.Definition.EncodeWithFilter(e, h.exports.filters)
		if errors.Is(err, logexport.ErrFiltered) || errors.Is(err, logexport.ErrMalformed) {
			return nil
		}
		if err != nil {
			return err
		}
		path := t.directory() + "/" + e.Time.UTC().Format("2006/01/02/15") + suffix
		return batch.append(path, line)
	})
	if err != nil {
		return err
	}
	if w.cursor.Count != 0 {
		return logexport.ErrConflict
	}
	return nil
}

func (h *Handler) recoverWindow(ctx context.Context, d *client.Client, ep *portainer.Endpoint, s collectorStatus) (int, error) {
	if !h.localReady(s.collectorRegistration) || s.QuotaSuspended || s.PendingStop || s.Paused ||
		s.ReplayStarted <= 0 || s.CutoverAt <= s.ReplayStarted || s.CutoverAt-s.ReplayStarted > int64(time.Minute) ||
		len(s.ReplayCursors) != len(s.ActiveRoutes) {
		return 0, logexport.ErrConflict
	}
	// Wait for the exclusive end of the old writer's range. The active VRL
	// program accepts only timestamps >= CutoverAt, including during retries.
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(time.Until(time.Unix(0, s.CutoverAt).Add(250 * time.Millisecond))):
	}
	c, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil || c.Version != s.LocalVersion || h.approvalRevoked(c) {
		return 0, logexport.ErrConflict
	}
	targets, err := h.exportTargets(ctx, ep, c, "")
	if err != nil || len(targets) != len(s.ActiveRoutes) {
		return 0, logexport.ErrConflict
	}
	batch := replayBatch{segments: map[string][]byte{}}
	for _, t := range targets {
		if !slices.Contains(s.ActiveRoutes, replayKey(t)) {
			return 0, logexport.ErrConflict
		}
		if err := h.replayRoute(ctx, t, s, &batch); err != nil {
			return 0, err
		}
	}
	if !h.verifyLocal(ctx, d, ep, s) {
		return 0, logexport.ErrConflict
	}
	host := h.exports.host
	free, err := host.CollectorRoom()
	if err != nil || free-int64(batch.size) <= reserveBytes(s.LocalLimit) {
		return 0, logexport.ErrStorage
	}
	for name, data := range batch.segments {
		if err := host.PublishReplay(ctx, name, data); err != nil {
			return 0, err
		}
	}
	return batch.rows, nil
}

func (h *Handler) finishReplay(ctx context.Context, d *client.Client, ep *portainer.Endpoint, s collectorStatus) collectorStatus {
	if s.Migration != localReview || s.ReplayState != replayPending || s.SyncState != "Synced" || s.Problem != "" || s.QuotaSuspended {
		return s
	}
	if !s.ReplayReady {
		s.ReplayState = replayUncertain
	} else {
		rows, err := h.recoverWindow(ctx, d, ep, s)
		if err != nil {
			if errors.Is(err, logexport.ErrConflict) {
				s.ReplayState = replayUncertain
				s.ReplayCursors = nil
			} else {
				s.Problem = "Cannot verify Docker history, active routes or replay storage. Check the source and quota, then retry"
				return s
			}
		} else {
			s.ReplayState = replayComplete
			s.ReplayRows = rows
			s.ReplayCursors = nil
		}
	}
	if h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &s.collectorRegistration) != nil {
		s.Problem = "Cannot persist the replay result"
	}
	return s
}
