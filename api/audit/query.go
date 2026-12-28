package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/portainer/portainer/api/authlog"
	bolt "go.etcd.io/bbolt"
)

type Filter struct {
	Source, ID, Q, Actor, ActorType, ContainerID, Category, Action, Result, CorrelationID, Origin, Method string
	EnvironmentID, StackID, ActorID                                                                       int
	From, To                                                                                              int64
}

func (q Filter) prefix() []byte {
	switch {
	case q.ID != "":
		return []byte("i" + q.ID + "\x00")
	case q.CorrelationID != "":
		return []byte("c" + q.CorrelationID + "\x00")
	case q.ContainerID != "":
		return []byte("d" + q.ContainerID + "\x00")
	case q.ActorID > 0:
		return []byte("u" + strconv.Itoa(q.ActorID) + "\x00")
	case q.StackID > 0:
		return []byte("s" + strconv.Itoa(q.StackID) + "\x00")
	case q.EnvironmentID > 0:
		return []byte("e" + strconv.Itoa(q.EnvironmentID) + "\x00")
	case q.Action != "":
		return []byte("a" + q.Action + "\x00")
	}
	return nil
}
func (q Filter) matches(e Event) bool {
	if q.ID != "" && q.ID != e.ID || q.From > e.Timestamp || q.To > 0 && e.Timestamp >= q.To || q.ActorID > 0 && e.Actor.ID != q.ActorID ||
		q.EnvironmentID > 0 && q.EnvironmentID != e.EnvironmentID || q.StackID > 0 && q.StackID != e.StackID ||
		q.ContainerID != "" && q.ContainerID != e.ContainerID || q.ActorType != "" && q.ActorType != e.Actor.Type ||
		q.Action != "" && q.Action != e.Action || q.Result != "" && q.Result != e.Result || q.Category != "" && q.Category != e.Category ||
		q.CorrelationID != "" && q.CorrelationID != e.CorrelationID || q.Origin != "" && !strings.Contains(e.Origin, q.Origin) || q.Method != "" && q.Method != e.Method {
		return false
	}
	if q.Actor != "" && !strings.Contains(strings.ToLower(e.Actor.Name), strings.ToLower(q.Actor)) {
		return false
	}
	if q.Q != "" {
		for _, value := range []string{e.Actor.Name, e.TargetName, e.TargetID, e.Action, e.ReasonCode, e.ContainerID, e.CorrelationID, e.RunID, e.Origin, e.ID, e.Commit} {
			if strings.Contains(strings.ToLower(value), strings.ToLower(q.Q)) {
				return true
			}
		}
		return false
	}
	return true
}

func (s *Store) Tail(source string) uint64 {
	if source == "authentication" {
		if s.auth == nil {
			return 0
		}
		return s.auth.Tail()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.seq
}
func (s *Store) ReplayStart(ctx context.Context, source string, from int64) (uint64, error) {
	if source == "authentication" {
		return authlog.DayStart(from), ctx.Err()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.segments {
		if p.day >= from/86400 {
			return p.first - 1, ctx.Err()
		}
	}
	return s.seq, ctx.Err()
}
func authenticationEvent(seq uint64, v authlog.Event) Event {
	e := Event{Seq: seq, SchemaVersion: 1, ID: v.ID, Timestamp: v.Timestamp, RecordedAt: v.Timestamp, Category: "security", Action: "login", Actor: Actor{Type: "user", ID: v.UserID, Name: v.Username}, Origin: v.Origin, StatusCode: v.StatusCode, Method: []string{"unknown", "internal", "ldap", "oauth"}[v.Context], RateLimited: v.RateLimited, SuppressedRateLimited: v.SuppressedRateLimited, Result: "succeeded"}
	if v.Type == authlog.Logout {
		e.Action = "logout"
	}
	if v.Type == authlog.Failure {
		e.Result = "failed"
	}
	return e
}

// VectorBatch uses ascending sequence keys. Gaps are explicit even when
// retention removed every row ahead of a destination's checkpoint.
func (s *Store) VectorBatch(ctx context.Context, source string, after uint64, limit int) ([]Event, bool, error) {
	limit = min(100, max(1, limit))
	out := make([]Event, 0, limit)
	if source == "authentication" {
		if s.auth == nil {
			return nil, true, errors.New("authentication unavailable")
		}
		status, err := s.auth.Visit(ctx, after, math.MaxUint64, false, func(seq uint64, e authlog.Event) bool {
			out = append(out, authenticationEvent(seq, e))
			return len(out) < limit
		})
		cutoff := authlog.DayStart(time.Now().UTC().AddDate(0, 0, 1-s.cfg.Load().AuthenticationDays).Unix())
		return out, status.Partial || after > 0 && after < cutoff, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	gap := false
	for _, p := range s.segments {
		if p.last <= after {
			continue
		}
		err := s.view(p, func(tx *bolt.Tx) error {
			c := tx.Bucket(rows).Cursor()
			for k, v := c.Seek(key(after + 1)); k != nil && len(out) < limit; k, v = c.Next() {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				var e Event
				if err := json.Unmarshal(v, &e); err != nil {
					return err
				}
				e.Seq = decode(k)
				if e.Seq != after+1 {
					gap = true
				}
				after = e.Seq
				out = append(out, e)
			}
			return nil
		})
		if err != nil {
			return nil, gap, err
		}
		if len(out) >= limit {
			break
		}
	}
	return out, gap || len(out) == 0 && after < s.seq, nil
}

type Page struct {
	Items        []Event              `json:"items"`
	NextCursor   string               `json:"nextCursor"`
	Snapshot     string               `json:"snapshot"`
	Partial      bool                 `json:"partial"`
	SourceStatus authlog.SourceStatus `json:"sourceStatus"`
	Next         uint64               `json:"-"`
}

func (s *Store) Query(ctx context.Context, q Filter, through uint64, limit int) (Page, error) {
	page := Page{Items: make([]Event, 0, limit), SourceStatus: authlog.SourceStatus{Available: true}}
	if through == 0 {
		return page, nil
	}
	scanned := 0
	deadline := time.Now().Add(1900 * time.Millisecond)
	visit := func(e Event) bool {
		scanned++
		if q.matches(e) {
			page.Items = append(page.Items, e)
		}
		if scanned >= 20000 || time.Now().After(deadline) || len(page.Items) >= limit {
			if e.Seq > 1 {
				page.Next = e.Seq - 1
			}
			if len(page.Items) < limit {
				page.Partial = true
			}
			return false
		}
		return true
	}
	if q.Source == "authentication" {
		if s.auth == nil {
			return page, errors.New("authentication unavailable")
		}
		if q.ID != "" {
			v, err := s.auth.ByID(ctx, q.ID)
			if errors.Is(err, os.ErrNotExist) {
				return page, nil
			}
			if err != nil {
				return page, err
			}
			page.Items = append(page.Items, authenticationEvent(0, v))
			return page, nil
		}
		if q.To > 0 {
			through = min(through, authlog.DayStart(q.To-1+86400))
		}
		// An authentication cursor addresses a JSONL line boundary, not a row
		// number. Read one further line to obtain that boundary exactly.
		var stopped bool
		status, err := s.auth.Visit(ctx, authlog.DayStart(q.From), through, true, func(seq uint64, v authlog.Event) bool {
			if stopped {
				page.Next = seq
				return false
			}
			stopped = !visit(authenticationEvent(seq, v))
			page.Next = 0
			return true
		})
		for _, e := range page.Items {
			s.auth.Remember(e.ID, e.Seq)
		}
		page.SourceStatus = status
		page.Partial = page.Partial || status.Partial
		return page, err
	}
	page.SourceStatus.Partial = s.recoveryRequired || (s.partial.Load() && s.gapEnd.Load() >= q.From && (q.To == 0 || q.To > s.gapStart.Load()))
	if page.SourceStatus.Partial {
		page.SourceStatus.Message = "Some activity records may be missing."
	}
	s.mu.RLock()
	segments := slices.Clone(s.segments)
	s.mu.RUnlock()
	prefix := q.prefix()
	for i := len(segments) - 1; i >= 0; i-- {
		p := segments[i]
		if p.count == 0 || p.first > through || p.day < q.From/86400 || q.To > 0 && p.day > (q.To-1)/86400 {
			continue
		}
		if ctx.Err() != nil {
			return page, ctx.Err()
		}
		if time.Now().After(deadline) {
			page.Next = min(through, p.last)
			page.Partial = true
			break
		}
		stopped := false
		leaseDeadline := time.Now().Add(80 * time.Millisecond)
		s.mu.RLock()
		err := s.view(p, func(tx *bolt.Tx) error {
			b := tx.Bucket(rows)
			c := b.Cursor()
			if len(prefix) > 0 {
				c = tx.Bucket(index).Cursor()
			}
			target := binaryKey(prefix, min(p.last, through))
			k, v := c.Seek(target)
			if k == nil {
				k, v = c.Last()
			} else if !bytes.Equal(k, target) {
				k, v = c.Prev()
			}
			for ; k != nil && bytes.HasPrefix(k, prefix); k, v = c.Prev() {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if len(k) != len(prefix)+8 {
					return errors.New("invalid audit index")
				}
				seq := decode(k[len(prefix):])
				if len(prefix) > 0 {
					v = b.Get(key(seq))
				}
				var e Event
				if err := json.Unmarshal(v, &e); err != nil {
					return err
				}
				e.Seq = seq
				if !visit(e) {
					stopped = true
					break
				}
				if scanned%64 == 0 && time.Now().After(leaseDeadline) {
					page.Next = e.Seq - 1
					page.Partial = true
					stopped = true
					break
				}
			}
			return nil
		})
		s.mu.RUnlock()
		if err != nil {
			return page, err
		}
		if stopped {
			break
		}
	}
	return page, nil
}
func binaryKey(prefix []byte, seq uint64) []byte { return append(bytes.Clone(prefix), key(seq)...) }
