package endpoints

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	rm "github.com/portainer/portainer/api/docker/resourcemetrics"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"golang.org/x/sync/singleflight"
)

// Only the authenticated Docker proxy decides which containers are visible.
// Rebuild names, membership and health from a fresh list on every request.
type dockerWorkload struct {
	ID, State, Status string
	Names             []string
	Labels            map[string]string
}

type counters map[string]uint64
type observation struct {
	at      time.Time
	started string
	bytes   [4]counters
}

type workloadUsage struct {
	At     time.Time `json:"at"`
	CPU    *float64  `json:"cpu"`
	Memory *float64  `json:"memory"`
	RX     *float64  `json:"rx"`
	TX     *float64  `json:"tx"`
	Read   *float64  `json:"read"`
	Write  *float64  `json:"write"`
}
type workload struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Project string         `json:"project"`
	Service string         `json:"service"`
	State   string         `json:"state"`
	Usage   *workloadUsage `json:"usage"`
}

func rate(before, after counters, seconds float64) *float64 {
	if seconds <= 0 || len(before) == 0 || len(before) != len(after) {
		return nil
	}
	var delta float64
	for k, x := range after {
		y, ok := before[k]
		if !ok || x < y {
			return nil
		}
		delta += float64(x - y)
	}
	return rm.Number(delta / seconds)
}

func measure(inspect rm.Inspect, info rm.Info, stats rm.Stats, prev observation) (workloadUsage, observation) {
	u := rm.Container(inspect, info, &stats, nil)
	now := observation{at: stats.Read, started: inspect.State.StartedAt, bytes: [4]counters{{}, {}, {}, {}}}
	for name, n := range stats.Networks {
		now.bytes[0][name] = n.RX
		now.bytes[1][name] = n.TX
	}
	for _, io := range stats.Block.IO {
		key := fmt.Sprintf("%d:%d", io.Major, io.Minor)
		switch strings.ToLower(io.Op) {
		case "read":
			now.bytes[2][key] = io.Value
		case "write":
			now.bytes[3][key] = io.Value
		}
	}
	out := workloadUsage{At: u.SampledAt, CPU: u.CPU.Used, Memory: u.Memory.Used}
	if now.started != "" && prev.started == now.started && !prev.at.IsZero() {
		seconds := now.at.Sub(prev.at).Seconds()
		out.RX = rate(prev.bytes[0], now.bytes[0], seconds)
		out.TX = rate(prev.bytes[1], now.bytes[1], seconds)
		out.Read = rate(prev.bytes[2], now.bytes[2], seconds)
		out.Write = rate(prev.bytes[3], now.bytes[3], seconds)
	}
	return out, now
}

type workloadBatch struct {
	at      time.Time
	cursor  int
	samples map[string]*workloadUsage
	history map[string]observation
}
type workloadCache struct {
	mu      sync.Mutex
	entries map[string]workloadBatch
	flight  singleflight.Group
}

// Build immutable snapshots per environment, target and user. Only IDs that
// are still authorized in the calling request are joined back to this batch.
func (c *workloadCache) sample(m *metricsReader, ids []string, info rm.Info) (workloadBatch, error) {
	ch := c.flight.DoChan(m.key, func() (any, error) {
		c.mu.Lock()
		prev := c.entries[m.key]
		c.mu.Unlock()
		if time.Since(prev.at) < 30*time.Second {
			return prev, nil
		}
		batchTimeout := 15 * time.Second
		shortBudget := false
		if deadline, ok := m.r.Context().Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return workloadBatch{}, context.DeadlineExceeded
			}
			budget := remaining - 3*time.Second
			if budget <= 0 {
				budget = remaining / 2
			}
			if budget < batchTimeout {
				batchTimeout = budget
				if batchTimeout < 1500*time.Millisecond {
					shortBudget = true
				}
			}
		}
		batchCtx, cancel := context.WithTimeout(context.WithoutCancel(m.r.Context()), batchTimeout)
		defer cancel()
		bm := *m
		bm.r = m.r.Clone(batchCtx)

		b := workloadBatch{cursor: prev.cursor, samples: map[string]*workloadUsage{}, history: map[string]observation{}}
		sort.Strings(ids)
		for _, id := range ids {
			if p, ok := prev.history[id]; ok && time.Since(p.at) < 10*time.Minute && len(b.history) < 600 {
				b.history[id] = p
			}
		}
		// Three reads at a time for this batch, also under the global cache semaphore.
		n := min(len(ids), 30)
		var nextIdx atomic.Int64
		doneSlots := make([]bool, n)
		var wg sync.WaitGroup
		var mu sync.Mutex
		markDone := func(idx int) {
			mu.Lock()
			doneSlots[idx] = true
			mu.Unlock()
		}
		for worker := 0; worker < min(n, 3); worker++ {
			wg.Go(func() {
				for batchCtx.Err() == nil {
					i := int(nextIdx.Add(1) - 1)
					if i >= n {
						return
					}
					id := ids[(prev.cursor+i)%len(ids)]
					var inspect rm.Inspect
					if _, err := bm.read("/containers/"+id+"/json", &inspect, 0); err != nil {
						if batchCtx.Err() != nil {
							return
						}
						markDone(i)
						continue
					}
					if inspect.ID != id || !inspect.State.Running || inspect.State.Paused {
						markDone(i)
						continue
					}
					var stats rm.Stats
					if _, err := bm.read("/containers/"+id+"/stats?stream=false", &stats, 30*time.Second); err != nil {
						if batchCtx.Err() != nil {
							return
						}
						markDone(i)
						continue
					}
					if stats.Read.IsZero() {
						markDone(i)
						continue
					}
					if start, err := time.Parse(time.RFC3339Nano, inspect.State.StartedAt); err == nil && stats.Read.Before(start) {
						markDone(i)
						continue
					}
					u, o := measure(inspect, info, stats, prev.history[id])
					mu.Lock()
					b.samples[id] = &u
					b.history[id] = o
					doneSlots[i] = true
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		b.at = time.Now().UTC()
		// Fail loudly when timeout prevented collecting any sample so UI keeps prior
		// rankings and engages exponential backoff instead of rendering empty tables.
		if len(ids) > 0 && len(b.samples) == 0 && batchCtx.Err() != nil {
			return workloadBatch{}, batchCtx.Err()
		}
		if n > 0 {
			step := 0
			for step < n && doneSlots[step] {
				step++
			}
			if step > 0 {
				b.cursor = (prev.cursor + step) % len(ids)
			}
		}
		// Avoid poisoning the 30s cache with an artificially truncated batch caused by
		// a short-deadline leader request.
		if shortBudget && len(b.samples) < n {
			return b, nil
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.entries == nil {
			c.entries = make(map[string]workloadBatch)
		}
		if len(c.entries) >= 128 {
			oldest := m.key
			for k, e := range c.entries {
				if c.entries[oldest].at.IsZero() || e.at.Before(c.entries[oldest].at) {
					oldest = k
				}
			}
			delete(c.entries, oldest)
		}
		c.entries[m.key] = b
		return b, nil
	})
	select {
	case <-m.r.Context().Done():
		return workloadBatch{}, m.r.Context().Err()
	case r := <-ch:
		if r.Err != nil {
			return workloadBatch{}, r.Err
		}
		return r.Val.(workloadBatch), nil
	}
}

func (c *workloadCache) workloads(m *metricsReader, info rm.Info) ([]workload, time.Time, error) {
	var list []dockerWorkload
	if _, err := m.read("/containers/json?all=1", &list, 0); err != nil {
		return nil, time.Time{}, err
	}
	rows := make([]workload, 0, len(list))
	ids := []string{}
	for _, v := range list {
		if len(v.ID) != 64 || !metricsContainerID.MatchString(v.ID) {
			continue
		}
		row := workload{ID: v.ID, Name: v.ID[:12], State: v.State, Project: v.Labels["com.docker.compose.project"], Service: v.Labels["com.docker.compose.service"]}
		if len(v.Names) > 0 {
			row.Name = strings.TrimPrefix(v.Names[0], "/")
		}
		if v.State == "running" {
			ids = append(ids, v.ID)
			if strings.Contains(v.Status, "(unhealthy)") {
				row.State = "unhealthy"
			}
		}
		rows = append(rows, row)
	}
	b, err := c.sample(m, ids, info)
	if err != nil {
		return nil, time.Time{}, err
	}
	for i := range rows {
		if rows[i].State == "running" || rows[i].State == "unhealthy" {
			rows[i].Usage = b.samples[rows[i].ID]
		}
	}
	return rows, b.at, nil
}

func (h *Handler) workloadMetrics(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("view") != "workloads" {
		return httperror.BadRequest("Select the workloads view", nil)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	_, m, herr := h.metricsReader(r.WithContext(ctx))
	if herr != nil {
		return herr
	}
	var info rm.Info
	if _, err := m.read("/info", &info, 30*time.Second); err != nil {
		return &httperror.HandlerError{StatusCode: http.StatusBadGateway, Message: "Docker information unavailable", Err: err}
	}
	if info.OSType != "linux" || (info.Swarm.LocalNodeState != "" && info.Swarm.LocalNodeState != "inactive") {
		return httperror.BadRequest("Workload monitoring requires Docker Standalone on Linux", nil)
	}
	rows, at, err := h.workloadSamples.workloads(m, info)
	if err != nil {
		return &httperror.HandlerError{StatusCode: http.StatusBadGateway, Message: "Workload metrics unavailable", Err: err}
	}
	return response.JSON(w, map[string]any{"sampledAt": at, "containers": rows, "accounting": info.CgroupDriver != "none"})
}
