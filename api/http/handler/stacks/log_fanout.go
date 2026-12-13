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
	target exportTarget
	queue  chan logexport.Event
	cancel context.CancelFunc
	done   chan struct{}
}

type logFeed struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.RWMutex
	routes map[string]*logRoute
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
		route := &logRoute{t, make(chan logexport.Event, 32), cancel, make(chan struct{})}
		f.routes[key] = route
		go route.deliver(ctx, rt)
	}
}

func (h *Handler) runLogExports(rt *logRuntime) {
	active := map[string]*logFeed{}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	since := time.Now()
	for rt.ctx.Err() == nil {
		wanted := h.desiredReaders(rt)
		groups := groupFeeds(wanted)
		for key, f := range active {
			if groups[key] == nil || ended(f.done) {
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
			ctx, cancel := context.WithCancel(rt.ctx)
			f := &logFeed{ctx: ctx, cancel: cancel, done: make(chan struct{}), routes: make(map[string]*logRoute)}
			active[key] = f
			f.reconcile(rt, targets)
			for _, t := range targets {
				t.rule.Definition.Stream = "both"
				go h.readFeed(f, rt, t, since)
				break
			}
		}
		since = time.Now()
		select {
		case <-rt.ctx.Done():
			return
		case <-tick.C:
		case <-rt.wake:
		}
	}
}

func (h *Handler) readFeed(f *logFeed, rt *logRuntime, t exportTarget, start time.Time) {
	defer close(f.done)
	err := h.streamLogs(f.ctx, t, start, time.Time{}, func(e logexport.Event) error { return f.distribute(rt, e) })
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.routes {
		if err != nil && f.ctx.Err() == nil {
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
	}
	return path, len(line), err
}
