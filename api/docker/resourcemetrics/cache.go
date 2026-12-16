package resourcemetrics

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type Sample struct {
	Data []byte
	At   time.Time
}

type GetOptions struct {
	TTL      time.Duration
	StaleTTL time.Duration
	NegTTL   time.Duration
	Slow     bool
}

type entry struct {
	Sample
	expires    time.Time
	staleUntil time.Time
	negErr     error
}

type Cache struct {
	mu        sync.Mutex
	entries   map[string]entry
	flight    singleflight.Group
	slots     chan struct{}
	slowSlots chan struct{}
}

func NewCache() *Cache {
	return &Cache{
		entries:   map[string]entry{},
		slots:     make(chan struct{}, 12),
		slowSlots: make(chan struct{}, 3),
	}
}

func (c *Cache) slotPool(slow bool) chan struct{} {
	if slow && c.slowSlots != nil {
		return c.slowSlots
	}
	return c.slots
}

func (c *Cache) fresh(ctx context.Context, slow bool, fetch func() ([]byte, error)) (Sample, error) {
	pool := c.slotPool(slow)
	select {
	case pool <- struct{}{}:
		defer func() { <-pool }()
	case <-ctx.Done():
		return Sample{}, ctx.Err()
	}
	data, err := fetch()
	return Sample{Data: data, At: time.Now().UTC()}, err
}

// Only measurements are cached. Callers must authorize the environment and
// resource on EVERY request, before entering this cache.
func (c *Cache) Get(ctx context.Context, key string, ttl time.Duration, fetch func() ([]byte, error)) (Sample, error) {
	return c.GetWithOptions(ctx, key, GetOptions{TTL: ttl}, fetch)
}

func (c *Cache) GetWithOptions(ctx context.Context, key string, opts GetOptions, fetch func() ([]byte, error)) (Sample, error) {
	if opts.TTL <= 0 {
		return c.fresh(ctx, opts.Slow, fetch)
	}
	readEntry := func() (entry, bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		e, ok := c.entries[key]
		return e, ok
	}
	startFlight := func() <-chan singleflight.Result {
		return c.flight.DoChan(key, func() (any, error) {
			now := time.Now()
			if e, ok := readEntry(); ok && now.Before(e.expires) {
				if e.negErr != nil {
					return Sample{}, e.negErr
				}
				return e.Sample, nil
			}
			// Detach slot acquisition from the leader's request context so one
			// client disconnect does not abort coalesced callers.
			slotCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			s, err := c.fresh(slotCtx, opts.Slow, fetch)
			if err != nil {
				if opts.NegTTL > 0 {
					c.mu.Lock()
					now := time.Now()
					// Preserve a valid stale entry if still usable; otherwise cache short cooldown.
					if prev, ok := c.entries[key]; !ok || prev.negErr != nil || !now.Before(prev.staleUntil) {
						c.entries[key] = entry{
							expires:    now.Add(opts.NegTTL),
							staleUntil: now.Add(opts.NegTTL),
							negErr:     err,
						}
					} else {
						// Delay the next background refresh attempt without discarding usable stale data.
						prev.expires = now.Add(opts.NegTTL)
						c.entries[key] = prev
					}
					c.mu.Unlock()
				}
				return Sample{}, err
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			size := len(s.Data)
			now = time.Now()
			for k, e := range c.entries {
				if now.After(e.staleUntil) {
					delete(c.entries, k)
				} else {
					size += len(e.Data)
				}
			}
			for len(c.entries) >= 256 || (size > 32<<20 && len(c.entries) > 0) {
				var oldestKey string
				var oldestExp time.Time
				for k, e := range c.entries {
					if oldestKey == "" || e.staleUntil.Before(oldestExp) {
						oldestKey, oldestExp = k, e.staleUntil
					}
				}
				size -= len(c.entries[oldestKey].Data)
				delete(c.entries, oldestKey)
			}
			if len(s.Data) <= 8<<20 {
				exp := now.Add(opts.TTL)
				stale := exp
				if opts.StaleTTL > opts.TTL {
					stale = now.Add(opts.StaleTTL)
				}
				c.entries[key] = entry{Sample: s, expires: exp, staleUntil: stale}
			}
			return s, nil
		})
	}

	now := time.Now()
	if e, ok := readEntry(); ok {
		if now.Before(e.expires) {
			if e.negErr != nil {
				return Sample{}, e.negErr
			}
			return e.Sample, nil
		}
		if e.negErr == nil && opts.StaleTTL > opts.TTL && now.Before(e.staleUntil) {
			// Stale-while-revalidate: serve last valid sample immediately and refresh in background.
			_ = startFlight()
			return e.Sample, nil
		}
	}

	result := startFlight()
	select {
	case <-ctx.Done():
		return Sample{}, ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return Sample{}, r.Err
		}
		return r.Val.(Sample), nil
	}
}
