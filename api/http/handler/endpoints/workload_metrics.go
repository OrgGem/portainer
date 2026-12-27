package endpoints

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	rm "github.com/portainer/portainer/api/docker/resourcemetrics"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

// Only the authenticated Docker proxy decides which containers are visible.
// Rebuild names, membership and health from a fresh list on every request.
type dockerWorkload struct {
	ID, State, Status string
	Names             []string
	Labels            map[string]string
	Portainer         struct{ Agent struct{ NodeName string } }
}

type counters map[string]uint64
type observation struct {
	at      time.Time
	started string
	cpu     rm.CPUStats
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

func observe(inspect rm.Inspect, stats rm.Stats) observation {
	now := observation{at: stats.Read, started: inspect.State.StartedAt, cpu: stats.CPU, bytes: [4]counters{{}, {}, {}, {}}}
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
	return now
}

func measure(inspect rm.Inspect, info rm.Info, stats rm.Stats, prev observation) (workloadUsage, observation) {
	u := rm.Container(inspect, info, &stats, nil)
	now := observe(inspect, stats)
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

func (c *containerSampler) workloads(m *metricsReader, info rm.Info) ([]workload, time.Time, error) {
	var list []dockerWorkload
	if _, err := m.read("/containers/json?all=1", &list, 0); err != nil {
		return nil, time.Time{}, err
	}
	rows := make([]workload, 0, len(list))
	refs := []containerRef{}
	for _, v := range list {
		if len(v.ID) != 64 || !metricsContainerID.MatchString(v.ID) {
			continue
		}
		row := workload{ID: v.ID, Name: v.ID[:12], State: v.State, Project: v.Labels["com.docker.compose.project"], Service: v.Labels["com.docker.compose.service"]}
		if len(v.Names) > 0 {
			row.Name = strings.TrimPrefix(v.Names[0], "/")
		}
		if v.State == "running" {
			refs = append(refs, containerRef{id: v.ID})
			if strings.Contains(v.Status, "(unhealthy)") {
				row.State = "unhealthy"
			}
		}
		rows = append(rows, row)
	}
	set, err := c.sample(m, refs)
	if err != nil {
		return nil, time.Time{}, err
	}
	for i := range rows {
		if rows[i].State != "running" && rows[i].State != "unhealthy" {
			continue
		}
		s, ok := set.samples[rows[i].ID]
		if !ok || s.stats == nil || s.inspect.State.Paused {
			continue
		}
		u, _ := measure(s.inspect, info, *s.stats, s.prev)
		rows[i].Usage = &u
	}
	return rows, set.at, nil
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
	rows, at, err := h.containerSamples.workloads(m, info)
	if err != nil {
		return &httperror.HandlerError{StatusCode: http.StatusBadGateway, Message: "Workload metrics unavailable", Err: err}
	}
	return response.JSON(w, map[string]any{"sampledAt": at, "containers": rows, "accounting": info.CgroupDriver != "none"})
}
