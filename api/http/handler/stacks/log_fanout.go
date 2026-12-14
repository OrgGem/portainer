package stacks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/stacks/logexport"
)

type logRoute struct {
	cursor    logexport.ReplayCursor
	unordered bool
	target    exportTarget
	queue     chan logexport.Event
	cancel    context.CancelFunc
	done      chan struct{}
}

type logFeed struct {
	backlogUntil time.Time
	since        time.Time
	opened       chan struct{}
	release      <-chan struct{}
	stopRead     context.CancelFunc
	readCtx      context.Context
	environment  portainer.EndpointID
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	mu           sync.RWMutex
	routes       map[string]*logRoute
}

func feedRouteKey(t exportTarget) string {
	return fmt.Sprintf("%s/%p", replayKey(t), t.writer)
}

func groupFeeds(wanted map[string]exportTarget) map[string]map[string]exportTarget {
	groups := make(map[string]map[string]exportTarget)
	for key, t := range wanted {
		source := fmt.Sprintf("%d/%s/%s", t.endpoint.ID, t.rule.SourceID, t.replica.ID)
		if groups[source] == nil {
			groups[source] = make(map[string]exportTarget)
		}
		groups[source][key] = t
	}
	return groups
}

func ended(done chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// A slow downstream cannot block Docker or the other destinations. Count
// overflow on the affected rule rather than waiting with a shared lock.
func (f *logFeed) distribute(rt *logRuntime, e logexport.Event) error {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.ctx.Err() != nil {
		return f.ctx.Err()
	}
	for _, route := range f.routes {
		r := route.target.rule
		if e.Time.UnixNano() < r.EnabledAt {
			continue
		}
		stream := r.Definition.Stream
		if stream != "both" && stream != e.Stream {
			if e.Stream == "tty" {
				rt.update(r.ID, func(s *runtimeStatus) { s.Live.Problem = "TTY combines stdout and stderr. Select both streams." })
			}
			continue
		}
		if e.Time.Before(f.backlogUntil) {
			// Docker can return several seconds of retained history in one
			// read. Apply backpressure only for this finite Host backlog.
			select {
			case route.queue <- e:
			case <-route.done:
				return logexport.ErrCollector
			case <-f.ctx.Done():
				return f.ctx.Err()
			}
			continue
		}
		select {
		case route.queue <- e:
		default:
			rt.update(r.ID, func(s *runtimeStatus) { s.Live.Dropped++ })
		}
	}
	return nil
}

func (f *logFeed) reconcile(rt *logRuntime, targets map[string]exportTarget) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, r := range f.routes {
		if _, ok := targets[key]; !ok || ended(r.done) {
			r.cancel()
			delete(f.routes, key)
		}
	}
	for key, t := range targets {
		if f.routes[key] != nil {
			continue
		}
		ctx, cancel := context.WithCancel(f.ctx)
		route := &logRoute{target: t, queue: make(chan logexport.Event, 32), cancel: cancel, done: make(chan struct{})}
		f.routes[key] = route
		rt.workers.Add(1)
		go func() { defer rt.workers.Add(-1); route.deliver(ctx, rt) }()
	}
}

func (h *Handler) runLogExports(rt *logRuntime) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	since := time.Now()
	for rt.ctx.Err() == nil {
		rt.supervisor.Lock()
		if since.Before(rt.resumeAfter) {
			since = rt.resumeAfter
		}
		h.reconcileFeeds(rt, since, time.Time{})
		since = time.Now()
		rt.supervisor.Unlock()
		select {
		case <-rt.ctx.Done():
			return
		case <-tick.C:
		case <-rt.wake:
		}
	}
}

// The supervisor lock serializes the last legacy reader decision with a
// Local handoff. Delivery goroutines never acquire it.
func (h *Handler) reconcileFeeds(rt *logRuntime, since, backlogUntil time.Time) {
	if rt.active == nil {
		rt.active = map[string]*logFeed{}
	}
	active := rt.active
	wanted := h.desiredReaders(rt)
	groups := groupFeeds(wanted)
	retry := make(map[string]time.Time)
	for key, f := range active {
		if groups[key] == nil || ended(f.done) {
			if !ended(f.opened) && !f.backlogUntil.IsZero() {
				retry[key] = f.since
			}
			f.cancel()
			delete(active, key)
		}
	}
	h.pruneArchives(rt, wanted)
	for key, targets := range groups {
		if f := active[key]; f != nil {
			f.reconcile(rt, targets)
			continue
		}
		start, until := since, backlogUntil
		if earlier, ok := retry[key]; ok {
			start, until = earlier, time.Now()
		}
		active[key] = h.openFeed(rt, targets, start, until, nil)
	}
}

func (h *Handler) openFeed(rt *logRuntime, targets map[string]exportTarget, since, until time.Time, release <-chan struct{}) *logFeed {
	ctx, cancel := context.WithCancel(rt.ctx)
	readCtx, stopRead := context.WithCancel(ctx)
	f := &logFeed{since: since, opened: make(chan struct{}), release: release, backlogUntil: until, ctx: ctx, readCtx: readCtx, stopRead: stopRead, cancel: cancel, done: make(chan struct{}), routes: make(map[string]*logRoute)}
	f.reconcile(rt, targets)
	for _, t := range targets {
		t.rule.Definition.Stream = "both"
		f.environment = t.endpoint.ID
		rt.workers.Add(1)
		go func() { defer rt.workers.Add(-1); h.readFeed(f, rt, t, since) }()
		break
	}
	return f
}

func (h *Handler) readFeed(f *logFeed, rt *logRuntime, t exportTarget, start time.Time) {
	defer close(f.done)
	err := h.streamWhenReady(f.readCtx, t, start, time.Time{}, func() error {
		close(f.opened)
		if f.release != nil {
			select {
			case <-f.release:
			case <-f.readCtx.Done():
				return f.readCtx.Err()
			}
		}
		return nil
	}, func(e logexport.Event) error { return f.distribute(rt, e) })
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.routes {
		if err != nil && f.readCtx.Err() == nil {
			rt.update(r.target.rule.ID, func(s *runtimeStatus) { s.Live.Problem = "Reader stopped. Check Docker access and Compose ownership." })
		}
		close(r.queue)
	}
}

func (r *logRoute) deliver(ctx context.Context, rt *logRuntime) {
	defer close(r.done)
	t := r.target
	id := t.rule.ID
	rt.update(id, func(s *runtimeStatus) { s.Readers++; s.Live.Problem = "" })
	defer rt.update(id, func(s *runtimeStatus) { s.Readers-- })
	if t.writer == nil && rt.host.Start() != nil {
		rt.update(id, func(s *runtimeStatus) { s.Live.Problem = "Cannot start Host writer." })
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-r.queue:
			if !ok || ctx.Err() != nil {
				return
			}
			path, n, err := t.emit(ctx, rt, e)
			if ctx.Err() != nil {
				return
			}
			if t.writer == nil && (err == nil || errors.Is(err, logexport.ErrFiltered) || errors.Is(err, logexport.ErrMalformed)) {
				r.record(e.Time.UnixNano())
			}
			if errors.Is(err, logexport.ErrFiltered) {
				rt.update(id, func(s *runtimeStatus) { s.Live.Filtered++; s.Live.LastActivity = time.Now().Unix() })
				continue
			}
			if err != nil {
				rt.update(id, func(s *runtimeStatus) {
					s.Live.Dropped++
					if errors.Is(err, logexport.ErrFilterEngine) || errors.Is(err, logexport.ErrInvalid) {
						s.Live.Problem = "Vector could not evaluate the filter. Unchecked events are skipped."
					} else if !errors.Is(err, logexport.ErrMalformed) {
						s.Live.Problem = "Event rejected. Check size, quota and writer status."
					}
				})
				if errors.Is(err, logexport.ErrStorage) || errors.Is(err, logexport.ErrCollector) || errors.Is(err, logexport.ErrFilterEngine) {
					return
				}
				continue
			}
			rt.update(id, func(s *runtimeStatus) {
				s.Live.LastActivity = time.Now().Unix()
				s.Live.Rows++
				s.Live.Bytes += int64(n)
				s.Live.LastPath = path
			})
		}
	}
}

func (t exportTarget) emit(ctx context.Context, rt *logRuntime, e logexport.Event) (string, int, error) {
	if t.search != nil {
		var stackID portainer.StackID
		if t.stack != nil {
			stackID = t.stack.ID
		}
		return "", len(e.Message), t.writer.SearchWithFilter(ctx, e, t.endpoint.ID, stackID, t.rule.Definition, rt.filters)
	}
	line, err := t.rule.Definition.EncodeWithFilter(e, rt.filters)
	if err != nil {
		return "", 0, err
	}
	if ctx.Err() != nil {
		return "", 0, ctx.Err()
	}
	path := t.directory() + "/" + e.Time.UTC().Format("2006/01/02/15")
	if t.archive != nil {
		err = t.writer.Send(path, line)
		path = t.archive.Root(t.rule.Definition.DestinationID) + "continuous/" + path + "/"
	} else {
		path += "." + strings.ToLower(t.rule.Definition.Format.Codec)
		err = rt.host.Send(path, line)
		if err == nil {
			stamp := e.Time.UnixNano()
			for last := rt.lastHostEvent.Load(); last < stamp; last = rt.lastHostEvent.Load() {
				if rt.lastHostEvent.CompareAndSwap(last, stamp) {
					break
				}
			}
		}
	}
	return path, len(line), err
}
