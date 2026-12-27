package endpoints

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	rm "github.com/portainer/portainer/api/docker/resourcemetrics"
	"golang.org/x/sync/singleflight"
)

// Docker's stats endpoint waits about a second for a second CPU reading unless
// one-shot is set. The sampler takes single readings in parallel and keeps the
// previous ones to compute CPU usage and traffic rates itself.

const (
	sampleWorkers = 8
	// A hung container must not hold a worker for the whole batch.
	sampleCallTimeout = 5 * time.Second
	// Views opened at the same time share one measurement.
	sampleReuse = 10 * time.Second
	// Shorter windows are too noisy, longer ones no longer describe current usage.
	minSampleWindow = 500 * time.Millisecond
	maxSampleWindow = 150 * time.Second
	maxSampled      = 1000
	maxSampleSets   = 128
)

type containerRef struct{ id, node string }

type containerSample struct {
	inspected bool
	inspect   rm.Inspect
	stats     *rm.Stats   // nil when Docker returned no usable statistics
	prev      observation // baseline of the CPU usage and rates, if any
	last      observation // reading to use as the next baseline
}

type sampleSet struct {
	at      time.Time
	samples map[string]containerSample
}

func (s sampleSet) covers(refs []containerRef) bool {
	for _, ref := range refs {
		if _, ok := s.samples[ref.id]; !ok {
			return false
		}
	}
	return true
}

func (s sampleSet) measured() int {
	n := 0
	for _, sample := range s.samples {
		if sample.stats != nil {
			n++
		}
	}
	return n
}

// containerSampler keeps measurements per environment, target and user. Callers
// must only hand out containers which Docker listed for the current request.
type containerSampler struct {
	mu      sync.Mutex
	entries map[string]sampleSet
	flight  singleflight.Group
}

// forNode reads from one node of a Swarm Agent environment.
func (m metricsReader) forNode(node string) *metricsReader {
	if node != "" && m.target == "" {
		m.target = node
		m.key += node + ":"
	}
	return &m
}

// readNow bypasses the cache and gives up on a single call after a few seconds.
func (m *metricsReader) readNow(ctx context.Context, path string, target any) error {
	ctx, cancel := context.WithTimeout(ctx, sampleCallTimeout)
	defer cancel()
	_, err := m.readCtx(ctx, path, target, 0, sampleCallTimeout)
	return err
}

func (c *containerSampler) sample(m *metricsReader, refs []containerRef) (sampleSet, error) {
	refs = refs[:min(len(refs), maxSampled)]
	ch := c.flight.DoChan(m.key, func() (any, error) {
		c.mu.Lock()
		last := c.entries[m.key]
		c.mu.Unlock()
		if time.Since(last.at) < sampleReuse && last.covers(refs) {
			return last, nil
		}
		timeout := 20 * time.Second
		shortBudget := false
		if deadline, ok := m.r.Context().Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return sampleSet{}, context.DeadlineExceeded
			}
			budget := remaining - 3*time.Second
			if budget <= 0 {
				budget = remaining / 2
			}
			if budget < timeout {
				timeout = budget
				shortBudget = timeout < 1500*time.Millisecond
			}
		}
		// Other requests may be waiting for this result, so it does not stop
		// when the request which started it goes away.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(m.r.Context()), timeout)
		defer cancel()
		reader := *m
		reader.r = m.r.Clone(ctx)
		set := sampleSet{samples: collectSamples(ctx, &reader, refs, last)}
		set.at = time.Now().UTC()
		// Report a timeout which collected nothing, so the UI keeps its data
		// and backs off instead of showing empty values.
		if len(refs) > 0 && set.measured() == 0 && ctx.Err() != nil {
			return sampleSet{}, ctx.Err()
		}
		// A request with almost no time left must not leave a truncated result.
		if !shortBudget || set.covers(refs) {
			c.store(m.key, set)
		}
		return set, nil
	})
	select {
	case <-m.r.Context().Done():
		return sampleSet{}, m.r.Context().Err()
	case r := <-ch:
		if r.Err != nil {
			return sampleSet{}, r.Err
		}
		return r.Val.(sampleSet), nil
	}
}

func (c *containerSampler) store(key string, set sampleSet) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]sampleSet)
	}
	for k, e := range c.entries {
		if time.Since(e.at) > maxSampleWindow {
			delete(c.entries, k)
		}
	}
	if _, ok := c.entries[key]; !ok && len(c.entries) >= maxSampleSets {
		oldest := ""
		for k, e := range c.entries {
			if oldest == "" || e.at.Before(c.entries[oldest].at) {
				oldest = k
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = set
}

// samplingOrder puts containers which have not been read yet first and those
// which failed last time last, so slow ones cannot keep others from being measured.
func samplingOrder(refs []containerRef, last sampleSet) []containerRef {
	priority := func(ref containerRef) int {
		previous, ok := last.samples[ref.id]
		switch {
		case !ok:
			return 0
		case previous.stats != nil:
			return 1
		}
		return 2
	}
	ordered := slices.Clone(refs)
	slices.SortStableFunc(ordered, func(a, b containerRef) int { return priority(a) - priority(b) })
	return ordered
}

// collectSamples reads every container once. Those without an earlier reading to
// compare with are read again shortly after, alongside the first readings.
func collectSamples(ctx context.Context, m *metricsReader, refs []containerRef, last sampleSet) map[string]containerSample {
	type rereading struct {
		ref   containerRef
		after time.Time
	}
	samples := make(map[string]containerSample, len(refs))
	var mu sync.Mutex
	put := func(id string, s containerSample) {
		mu.Lock()
		defer mu.Unlock()
		samples[id] = s
	}

	again := make(chan rereading, len(refs))
	var rereaders sync.WaitGroup
	for range min(len(refs), sampleWorkers) {
		rereaders.Go(func() {
			for job := range again {
				select {
				case <-ctx.Done():
					continue
				case <-time.After(time.Until(job.after)):
				}
				mu.Lock()
				s := samples[job.ref.id]
				mu.Unlock()
				stats := readStats(ctx, m.forNode(job.ref.node), s.inspect)
				if stats == nil {
					continue
				}
				current := observe(s.inspect, *stats)
				if usableBaseline(s.last, current) {
					stats.PreviousCPU = s.last.cpu
					s.prev = s.last
				}
				s.stats, s.last = stats, current
				put(job.ref.id, s)
			}
		})
	}

	forEachContainer(ctx, samplingOrder(refs, last), func(ref containerRef) {
		reader := m.forNode(ref.node)
		var s containerSample
		if err := reader.readNow(ctx, "/containers/"+ref.id+"/json", &s.inspect); err != nil || s.inspect.ID != ref.id {
			if ctx.Err() == nil {
				put(ref.id, containerSample{})
			}
			return
		}
		s.inspected = true
		if !s.inspect.State.Running {
			put(ref.id, s)
			return
		}
		stats := readStats(ctx, reader, s.inspect)
		if stats == nil {
			// Out of time means not read, which is different from unreadable.
			if ctx.Err() == nil {
				put(ref.id, s)
			}
			return
		}
		s.stats, s.last = stats, observe(s.inspect, *stats)
		// Older daemons ignore one-shot and send their own previous reading.
		compare := stats.PreviousCPU.SystemCPUUsage == 0
		if compare {
			if previous := last.samples[ref.id].last; usableBaseline(previous, s.last) {
				stats.PreviousCPU = previous.cpu
				s.prev = previous
				compare = false
			}
		}
		put(ref.id, s)
		if compare && !s.inspect.State.Paused {
			again <- rereading{ref: ref, after: time.Now().Add(minSampleWindow)}
		}
	})
	close(again)
	rereaders.Wait()
	return samples
}

func forEachContainer(ctx context.Context, refs []containerRef, read func(containerRef)) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(len(refs), sampleWorkers) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1) - 1)
				if i >= len(refs) {
					return
				}
				read(refs[i])
			}
		})
	}
	wg.Wait()
}

func readStats(ctx context.Context, m *metricsReader, inspect rm.Inspect) *rm.Stats {
	var stats rm.Stats
	path := fmt.Sprintf("/containers/%s/stats?stream=false&one-shot=true", inspect.ID)
	if err := m.readNow(ctx, path, &stats); err != nil || stats.Read.IsZero() {
		return nil
	}
	if start, err := time.Parse(time.RFC3339Nano, inspect.State.StartedAt); err == nil && stats.Read.Before(start) {
		return nil
	}
	return &stats
}

// usableBaseline reports whether two readings belong to the same run of the
// container and are far enough apart, but not too far, to be compared.
func usableBaseline(previous, current observation) bool {
	if previous.started == "" || previous.started != current.started || previous.at.IsZero() {
		return false
	}
	age := current.at.Sub(previous.at)
	return age >= minSampleWindow && age <= maxSampleWindow
}
