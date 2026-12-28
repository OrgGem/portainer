package audit

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"slices"
	"time"
)

const (
	vectorMaxBytes = 256 << 10
	vectorMaxRows  = 100
)

type vectorSender struct {
	f        *Forwarder
	target   *vectorTarget
	client   *http.Client
	expires  time.Time
	nextSend time.Time
	isolate  string
}

// One owner per destination. A single active receiver can use 512 KiB/s.
// Two active receivers together cannot exceed 1 MiB/s over sustained load.
func (s *vectorSender) send(ctx context.Context, body []byte) vectorResponse {
	if wait := time.Until(s.nextSend); wait > 0 {
		select {
		case <-ctx.Done():
			return vectorResponse{err: ctx.Err()}
		case <-time.After(wait):
		}
	}
	if s.client == nil || time.Now().After(s.expires) {
		if s.client != nil {
			s.client.CloseIdleConnections()
		}
		client, err := s.f.client(s.target.d)
		if err != nil {
			return vectorResponse{err: err}
		}
		s.client = client
		s.expires = time.Now().Add(30 * time.Second)
	}
	s.nextSend = time.Now().Add(time.Second * time.Duration(len(body)) / (512 << 10))
	return postVector(ctx, s.client, s.target.d, body)
}

// Only use the last scanned sequence. Filtering out a row is a deliberate
// local policy decision; a transport failure is not.
func vectorBody(d Destination, rows []Event, source string, through uint64, job *ReplayJob) (body []byte, throughRead uint64, n int) {
	for _, e := range rows {
		if e.Seq > through {
			break
		}
		include := source == "activity" && slices.Contains(d.Categories, e.Category) || source == "authentication" && d.Authentication
		if include && (d.EnvironmentID == 0 || d.EnvironmentID == e.EnvironmentID) &&
			(job == nil || e.Timestamp >= job.From && e.Timestamp < job.To) {
			if d.HideIP {
				e.Origin = ""
			}
			data, err := json.Marshal(e)
			if err != nil || len(body)+len(data)+1 > vectorMaxBytes {
				break
			}
			body = append(body, data...)
			body = append(body, '\n')
			n++
		}
		throughRead = e.Seq
	}
	return
}

func (s *vectorSender) live(ctx context.Context, source string) (bool, vectorResponse) {
	t, f := s.target, s.f
	p := t.point // only the current worker writes this checkpoint
	after := p.Cursor.get(source)
	end := f.store.Tail(source)
	if end <= after {
		return false, vectorResponse{}
	}
	limit := vectorMaxRows
	if s.isolate == source {
		limit = 1
	}
	rows, gap, err := f.store.VectorBatch(ctx, source, after, limit)
	if err != nil {
		return false, vectorResponse{err: errors.New("cannot read the audit journal")}
	}
	body, last, count := vectorBody(t.d, rows, source, end, nil)
	if last <= after {
		if gap && len(rows) == 0 {
			last = end
		} else {
			return false, vectorResponse{err: errors.New("audit source unavailable or incomplete")}
		}
	}
	p.Gap = p.Gap || gap
	if count > 0 {
		response := s.send(ctx, body)
		if response.err != nil {
			switch response.code {
			case http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge:
				// Isolate the row without advancing a larger failed batch. Keep the
				// rejected event in the journal for a manual replay after correction.
				if count > 1 {
					s.isolate = source
					return true, vectorResponse{}
				}
				p.Gap = true
				p.Rejected++
			default:
				return false, response
			}
		} else {
			p.Sent += uint64(count)
			p.LastAck = time.Now().Unix()
		}
		if s.isolate == source {
			s.isolate = ""
		}
	}
	p.Cursor.set(source, last)
	return last < end, vectorResponse{err: f.commit(t, p)}
}

func (s *vectorSender) replay(ctx context.Context) {
	f, t := s.f, s.target
	f.mu.Lock()
	j := t.job
	if j == nil || j.job.State != "Running" {
		f.mu.Unlock()
		return
	}
	job := j.job
	f.mu.Unlock()
	// Snapshot upper bounds are independent of the live cursor. A replay never
	// advances live progress, including when the receiver rejects a record.
	jobCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(j.ctx, cancel)
	defer stop()
	defer cancel()
	n, done, err := s.replayBatch(jobCtx, j, job)
	f.mu.Lock()
	defer f.mu.Unlock()
	if j.job.State != "Running" {
		return
	}
	j.job.Sent += uint64(n)
	if err != nil {
		j.job.State = "Failed"
		j.job.Error = err.Error()
		j.cancel()
	} else if done {
		j.job.State = "Completed"
		j.cancel()
	}
}

func (s *vectorSender) replayBatch(ctx context.Context, j *replayState, job ReplayJob) (int, bool, error) {
	d := s.target.d
	sources := d.sources()
	source := sources[j.source]
	if !j.started {
		after, err := s.f.store.ReplayStart(ctx, source, job.From)
		if err != nil {
			return 0, false, errors.New("cannot read audit replay range")
		}
		j.cursor.set(source, after)
		j.started = true
	}
	after, end := j.cursor.get(source), j.end.get(source)
	count := 0
	if after < end {
		if j.scanned >= 1_000_000 || job.Sent >= 50_000 {
			return 0, false, errors.New("replay limit reached, select a narrower time range")
		}
		rows, gap, err := s.f.store.VectorBatch(ctx, source, after, min(vectorMaxRows, 50_000-int(job.Sent)))
		if err != nil || gap || len(rows) == 0 {
			return 0, false, errors.New("audit range unavailable or expired")
		}
		body, last, n := vectorBody(d, rows, source, end, &job)
		if last <= after {
			return 0, false, errors.New("invalid replay cursor")
		}
		if n > 0 {
			if res := s.send(ctx, body); res.err != nil {
				return 0, false, res.err
			}
		}
		count = n
		j.cursor.set(source, last)
		j.scanned += len(rows)
	}
	if j.cursor.get(source) >= end {
		j.source++
		j.started = false
	}
	return count, j.source == len(sources), nil
}

func (f *Forwarder) run(ctx context.Context, t *vectorTarget) {
	s := vectorSender{f: f, target: t}
	defer func() {
		if s.client != nil {
			s.client.CloseIdleConnections()
		}
	}()
	sources := t.d.sources()
	delay := time.Duration(0)
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		case <-t.wake:
			if failures > 0 {
				continue
			} // a replay must not bypass receiver backoff
		}
		if ctx.Err() != nil {
			return
		}
		delay = time.Second
		var response vectorResponse
		for _, source := range sources {
			var more bool
			more, response = s.live(ctx, source)
			if response.err != nil {
				break
			}
			if more {
				delay = 100 * time.Millisecond
			}
		}
		if ctx.Err() != nil {
			return
		}
		if response.err == nil {
			s.replay(ctx)
		}
		f.mu.Lock()
		status := &t.status
		if response.err != nil {
			status.LastError = response.err.Error()
			status.State = "Retrying"
			if response.code >= 300 && response.code < 500 && response.code != 408 && response.code != 429 {
				status.Paused = true
				status.State = "Paused"
				status.RetryAt = 0
				if t.job != nil && t.job.job.State == "Running" {
					t.job.cancel()
					t.job.job.State = "Failed"
					t.job.job.Error = status.LastError
				}
				f.mu.Unlock()
				return
			}
			delay = max(response.retry, min(5*time.Minute, (time.Second<<min(9, failures))+rand.N(time.Second)))
			failures++
			status.RetryAt = time.Now().Add(delay).Unix()
		} else {
			failures = 0
			status.LastError = ""
			status.RetryAt = 0
			if t.point.Gap {
				status.State = "Gap detected"
			} else if t.point.LastAck != 0 {
				status.State = vectorAccepted
			}
			if t.job != nil && t.job.job.State == "Running" {
				delay = 100 * time.Millisecond
			}
		}
		f.mu.Unlock()
	}
}
