// Package trace collects a fixed set of safe operation metadata. It does not
// inspect request or response bodies. Authentication logs use their own store.
package trace

import (
	"bufio"
	"context"
	"maps"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/felixge/httpsnoop"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/pkg/buildtrace"
	"github.com/portainer/portainer/pkg/libhttp"
	"golang.org/x/time/rate"
)

// Anyone can send requests that are rejected without ever signing in. Recording
// each one would let them push real history out of the journal, so they are
// sampled and the next sample says how many were skipped.
var anonymous = newSampler()

type sampler struct {
	mu      sync.Mutex
	limiter *rate.Limiter
	skipped uint64
}

func newSampler() *sampler {
	return &sampler{limiter: rate.NewLimiter(rate.Every(time.Minute), 10)}
}

func (s *sampler) allow(now time.Time) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.limiter.AllowN(now, 1) {
		s.skipped++
		return 0, false
	}
	skipped := s.skipped
	s.skipped = 0
	return skipped, true
}

type requestKey struct{}
type request struct {
	mu      sync.Mutex
	event   audit.Event
	handled bool
}

// Enrich adds typed details available only after authentication, validation or
// commit. All callbacks must be cheap, with no DB or network operations.
func Enrich(ctx context.Context, fn func(*audit.Event)) {
	if r, ok := ctx.Value(requestKey{}).(*request); ok {
		r.mu.Lock()
		defer r.mu.Unlock()
		fn(&r.event)
	}
}

// Handled means a business journal owns the final result. Never infer a
// second deployment result from the API status.
func Handled(ctx context.Context) {
	if r, ok := ctx.Value(requestKey{}).(*request); ok {
		r.mu.Lock()
		r.handled = true
		r.mu.Unlock()
	}
}

func Snapshot(ctx context.Context) (e audit.Event) {
	Enrich(ctx, func(x *audit.Event) { e = *x; e.Changes = maps.Clone(x.Changes) })
	return
}

// Start a new background context from a copy of the safe run metadata. Never
// retain request credentials, bodies or cancellation past the HTTP request.
func WithOperation(ctx context.Context, e audit.Event) context.Context {
	if !audit.Enabled() {
		return ctx
	}
	if e.CorrelationID == "" {
		e.CorrelationID = audit.NewID()
	}
	return buildtrace.WithObserver(context.WithValue(ctx, requestKey{}, &request{event: e}), Stage)
}

// Stage records a phase without changing the request's terminal status.
func Stage(ctx context.Context, action, result, reason string) {
	if !audit.Enabled() {
		return
	}
	e := Snapshot(ctx)
	if e.CorrelationID == "" {
		return
	}
	e.ID = ""
	e.Category = "deployment"
	e.Action = action
	e.Result = result
	e.ReasonCode = reason
	e.Changes = nil
	audit.Record(e)
}

func Change(e *audit.Event, key, old, new string) {
	if old == new {
		return
	}
	if e.Changes == nil {
		e.Changes = make(map[string]audit.Change)
	}
	e.Changes[key] = audit.Change{Before: old, After: new}
}

func ChangeInt(e *audit.Event, key string, old, new int) {
	Change(e, key, strconv.Itoa(old), strconv.Itoa(new))
}

func Identify(ctx context.Context, id int, name string, apiKey bool) {
	Enrich(ctx, func(e *audit.Event) {
		e.Actor = audit.Actor{Type: "user", ID: id, Name: name}
		if apiKey {
			e.Actor.Type = "api_token"
		}
	})
}

func Serve(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	if !audit.Enabled() || !strings.HasPrefix(r.URL.Path, "/api/") {
		next(w, r)
		return
	}
	e := classify(r)
	if e.Action == "" || !audit.EnabledFor(e.Category) {
		next(w, r)
		return
	}
	capture(w, r, next, e, audit.Record)
}

func capture(w http.ResponseWriter, r *http.Request, next http.HandlerFunc, e audit.Event, record func(audit.Event)) {
	e.CorrelationID = audit.NewID()
	e.Actor = audit.Actor{Type: "unknown"}
	e.Origin = libhttp.ClientIP(r, nil)
	state := &request{event: e}
	r = r.WithContext(buildtrace.WithObserver(context.WithValue(r.Context(), requestKey{}, state), Stage))

	// httpsnoop preserves interfaces such as Flusher, Hijacker and ReaderFrom.
	// A successful upgrade says nothing about the command's exit status.
	if e.Category == "container" && (e.Action == "container.browser" || e.Action == "container.attach" || e.Action == "container.exec.start") {
		w = httpsnoop.Wrap(w, httpsnoop.Hooks{Hijack: func(next httpsnoop.HijackFunc) httpsnoop.HijackFunc {
			return func() (net.Conn, *bufio.ReadWriter, error) {
				conn, rw, err := next()
				if err == nil {
					entry := Snapshot(r.Context())
					entry.Action += ".open"
					entry.Result = "accepted"
					entry.ID = audit.NewID()
					record(entry)
					Enrich(r.Context(), func(end *audit.Event) { end.ParentEventID = entry.ID; end.Action += ".close"; end.Result = "unknown" })
				}
				return conn, rw, err
			}
		}})
	}
	start := time.Now()
	code := 0
	defer func() {
		state.mu.Lock()
		done := state.event
		handled := state.handled
		state.mu.Unlock()
		if handled {
			return
		}
		done.DurationMS = time.Since(start).Milliseconds()
		done.StatusCode = code
		switch {
		case code == 401 || code == 403:
			done.Result = "denied"
		case code == 502 || code == 504 || code == 0 || r.Context().Err() != nil:
			done.Result = "unknown"
		case code >= 400:
			done.Result = "failed"
		case code == 202:
			done.Result = "accepted"
		case done.Result != "":
			if strings.HasSuffix(done.Action, ".close") {
				done.StatusCode = 0
			}
		case code >= 200 && code < 300:
			done.Result = "succeeded"
		default:
			done.Result = "unknown"
		}
		if done.Actor.Type == "unknown" && done.Result != "succeeded" && done.Result != "accepted" {
			skipped, ok := anonymous.allow(time.Now())
			if !ok {
				return
			}
			if skipped > 0 {
				Change(&done, "similarRequestsSkipped", "", strconv.FormatUint(skipped, 10))
			}
		}
		record(done)
	}()
	code = httpsnoop.CaptureMetrics(next, w, r).Code
}
