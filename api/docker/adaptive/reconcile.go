package adaptive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

const (
	maxInspect = 48
	maxUpdates = 6
)

func (c *Controller) sample(ctx context.Context, id string, h *host) error {
	ep, err := c.endpoint(h.Owner)
	if err != nil || !runtimepolicy.Eligible(ep) {
		return errors.New("resource policy endpoint unavailable")
	}
	cli, err := c.open(ep)
	if err != nil {
		return err
	}
	defer cli.Close()
	info, err := cli.Info(ctx)
	if err != nil || info.ID != id || info.OSType != "linux" || (info.Swarm.LocalNodeState != "" && info.Swarm.LocalNodeState != "inactive") || enforcing(h.Policy) && unsupported(info) != "" {
		return errors.New("Docker host identity or capability changed")
	}
	u, err := c.read(ctx, ep, info)
	if err != nil {
		return err
	}
	s := pressure(h.Policy, u, h.oom, info, time.Now())
	if s.Pressure == "unavailable" || !s.At.After(h.sample.At) {
		return errors.New("missing or stale Linux host counters")
	}
	limits, err := c.limits(ep)
	if err != nil {
		return err
	}
	collector, err := c.collector(ep.ID)
	if err != nil {
		return err
	}
	if enforcing(h.Policy) {
		release, err := runtimepolicy.LockHost(ctx, id)
		if err != nil {
			return err
		}
		defer release()
	}
	items, err := cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return err
	}
	if h.sample.Pressure != s.Pressure {
		h.count = 0
		h.event("Host", "pressure", fmt.Sprintf("%s · CPU %.1f%% · RAM %.1f%% · %d MiB available", s.Pressure, s.CPU, s.Memory, s.AvailableMiB))
	}
	h.oom = u.OOMKills
	h.sample = s
	h.count++
	h.message = ""
	if s.Pressure != "normal" {
		h.message = "Host pressure is " + s.Pressure + ". "
	}
	if h.Policy.Mode == "observe" {
		h.message += "Observe Only. No Docker updates or additional admission restrictions."
	}
	return c.reconcile(ctx, cli, info, h, items, limits.Normalized(), collector)
}

func infrastructure(v container.Summary, collector string) bool {
	if v.ID == "" || v.ID == collector || docker.IsManagedInfrastructureSummary(v) || v.Labels["com.docker.swarm.service.id"] != "" {
		return true
	}
	for _, name := range v.Names {
		n := strings.TrimPrefix(name, "/")
		if n == "portainer" || n == "portainer_agent" || strings.HasPrefix(n, "portainer-") || strings.HasPrefix(n, "portainer_agent.") {
			return true
		}
	}
	image := strings.ToLower(v.Image)
	return strings.Contains(image, "portainer/portainer") || strings.Contains(image, "portainer/agent") || strings.Contains(image, "orggem/portainer")
}

func workload(v container.Summary, p runtimepolicy.AdaptivePolicy) (Workload, runtimepolicy.Rule) {
	w := Workload{ID: v.ID, Name: v.ID[:min(12, len(v.ID))], Stack: v.Labels["com.docker.compose.project"], Service: v.Labels["com.docker.compose.service"]}
	if len(v.Names) > 0 {
		w.Name = strings.TrimPrefix(v.Names[0], "/")
	}
	r := p.RuleFor(w.Name, w.Stack, w.Service)
	w.Priority = r.Priority
	_, _, w.Managed = runtimepolicy.Allocation(v.Labels)
	return w, r
}

func running(v container.InspectResponse) bool {
	return v.ContainerJSONBase != nil && v.HostConfig != nil && v.State != nil && v.State.Running && !v.State.Paused && !v.State.Restarting && !v.State.Dead && !docker.IsManagedInfrastructureContainer(v)
}

type candidate struct {
	Workload
	rule     runtimepolicy.Rule
	cpu, mem int64
}

func cpuLimit(l Limits) int64 {
	if l.NanoCPUs > 0 {
		return l.NanoCPUs
	}
	if l.CPUQuota <= 0 {
		return 0
	}
	period := l.CPUPeriod
	if period <= 0 {
		period = defaultPeriod
	}
	return l.CPUQuota/period*nanoPerCPU + (l.CPUQuota%period*nanoPerCPU+period-1)/period
}

// Inventory all immutable allocations (including stopped containers). Only
// inspect a bounded rotating subset. Adopted containers take priority because
// their limits are not carried by labels and must be accounted for together.
func inventory(ctx context.Context, cli engine, h *host, items []container.Summary, collector string) ([]candidate, int64, int64, int64, int64, error) {
	var adopted, others []candidate
	seen := map[string]bool{}
	var cpu, mem, extraCPU, extraMem int64
	for _, v := range items {
		seen[v.ID] = true
		c, m, ok := runtimepolicy.Allocation(v.Labels)
		if _, label := v.Labels[runtimepolicy.Label]; label && !ok {
			return nil, 0, 0, 0, 0, errors.New("invalid runtime allocation")
		}
		if ok {
			cpu += c
			mem += m
			if cpu <= 0 || mem <= 0 {
				return nil, 0, 0, 0, 0, errors.New("runtime allocation overflow")
			}
		}
		if v.State != "running" || infrastructure(v, collector) {
			continue
		}
		w, r := workload(v, h.Policy)
		entry := candidate{Workload: w, rule: r, cpu: c, mem: m}
		if !ok && r.Adopt {
			adopted = append(adopted, entry)
		} else {
			others = append(others, entry)
		}
	}
	for id := range h.Changes {
		if !seen[id] {
			delete(h.Changes, id)
		}
	}
	if len(adopted) > maxInspect && enforcing(h.Policy) {
		return nil, 0, 0, 0, 0, errors.New("too many simultaneous adoptions")
	}
	batch := adopted[:min(len(adopted), maxInspect)]
	n := min(maxInspect-len(batch), len(others))
	for i := 0; i < n; i++ {
		batch = append(batch, others[(h.cursor+i)%len(others)])
	}
	if len(others) > 0 {
		h.cursor = (h.cursor + n) % len(others)
	}
	if len(adopted)+len(others) > maxInspect {
		h.message += " Showing a rotating batch of running workloads."
	}
	result := batch[:0]
	for _, v := range batch {
		ins, err := cli.ContainerInspect(ctx, v.ID)
		if err != nil || !running(ins) || ins.ID != v.ID {
			if v.rule.Adopt && !v.Managed {
				return nil, 0, 0, 0, 0, errors.New("adopted container changed")
			}
			continue
		}
		v.Current = LimitsFrom(ins.HostConfig)
		if !v.Managed && v.rule.Adopt {
			// Budget at least the original CPU, even after throttling. No
			// finite RAM allocation can be inferred from an unlimited container.
			v.cpu = cpuLimit(v.Current)
			if prev, ok := h.Changes[v.ID]; ok {
				v.cpu = max(v.cpu, cpuLimit(prev.Original))
			}
			v.mem = v.Current.Memory
			extraCPU += v.cpu
			extraMem += v.mem
		}
		result = append(result, v)
	}
	return result, cpu, mem, extraCPU, extraMem, ctx.Err()
}

func (c *Controller) reconcile(ctx context.Context, cli engine, info system.Info, h *host, items []container.Summary, limits portainer.RuntimeResourcePolicy, collector string) error {
	p := h.Policy
	rows, cpu, mem, extraCPU, extraMem, err := inventory(ctx, cli, h, items, collector)
	if err != nil {
		return err
	}
	total := int64(info.NCPU) * nanoPerCPU
	cpuBudget := part(total, min(100-p.ReserveCPU, limits.HostCPUPercent))
	memBudget := min(part(info.MemTotal, min(100-p.ReserveMemory, limits.HostMemoryPercent)), info.MemTotal-(int64(p.MinAvailableMiB)<<20))
	buildCPU, buildMem := runtimepolicy.ActiveBuildBudget(info.ID)
	unlimited := false
	for i := range rows {
		v := &rows[i]
		if v.Managed || !v.rule.Adopt {
			continue
		}
		if prior, changed := h.Changes[v.ID]; v.cpu == 0 || changed && cpuLimit(prior.Original) == 0 {
			cap := part(total, limits.CPUPercent)
			if v.rule.MaxCPUPercent > 0 {
				cap = min(cap, part(total, v.rule.MaxCPUPercent))
			}
			extraCPU += max(int64(0), cap-v.cpu)
			v.cpu = max(v.cpu, cap)
		}
		if v.mem <= 0 {
			unlimited = true
		}
	}
	over := cpu+extraCPU+buildCPU > cpuBudget || mem+extraMem+buildMem > memBudget || unlimited
	if !over && (cpu+extraCPU+buildCPU < 0 || mem+extraMem+buildMem < 0) {
		return errors.New("resource allocation overflow")
	}
	if over {
		h.message += " Allocations exceed the budget or adopted RAM is unlimited. Recreate affected workloads with smaller hard limits."
		h.event("Host", "budget", "New capacity requires bounded allocations within the host reserve")
	}
	h.workloads = []Workload{}
	available := h.sample.AvailableMiB
	held := (buildMem + runtimepolicy.PendingMemory(info.ID, h.sample.At) + (1 << 20) - 1) >> 20
	reads := 0
	writes := 0
	for _, v := range rows {
		base := v.Current
		prev, changed := h.Changes[v.ID]
		if changed {
			base = prev.Original
		}
		s := h.sample
		s.AvailableMiB = max(0, available-held)
		maxCPU := min(part(total, limits.CPUPercent), cpuBudget)
		maxMem := min(part(info.MemTotal, limits.MemoryPercent), memBudget)
		if v.cpu > 0 {
			maxCPU = min(v.cpu, maxCPU)
		}
		if v.mem > 0 {
			maxMem = min(v.mem, maxMem)
		}
		v.Proposed, v.Reason = Plan(p, v.rule, s, info, v.Current, base, maxCPU, max(1, maxMem), v.Managed)
		if !over && v.Proposed.Memory > v.Current.Memory {
			if reads >= maxUpdates || !needsMemory(ctx, cli, v.ID, v.Current.Memory) {
				noGrowth := p
				noGrowth.MemoryGrowth = false
				v.Proposed, v.Reason = Plan(noGrowth, v.rule, s, info, v.Current, base, maxCPU, maxMem, v.Managed)
				v.Reason += ". Growth needs a verified working set of at least 80%."
			}
			reads++
		}
		if over {
			if cpuLimit(v.Current) > 0 && cpuLimit(v.Proposed) > cpuLimit(v.Current) {
				v.Proposed.NanoCPUs = v.Current.NanoCPUs
				v.Proposed.CPUQuota = v.Current.CPUQuota
			}
			v.Proposed.Memory = v.Current.Memory
			v.Proposed.MemorySwap = v.Current.MemorySwap
			v.Proposed.MemoryReservation = min(v.Proposed.MemoryReservation, v.Current.MemoryReservation)
		}
		switch {
		case changed && prev.Applied != v.Current:
			v.Proposed = v.Current
			v.Reason = "Limits changed outside the controller. Review manually."
		case v.Proposed == v.Current:
		case p.Mode == "observe":
			available -= max(0, v.Proposed.Memory-v.Current.Memory+(1<<20)-1) >> 20
		case p.Mode != "hybrid":
		case h.count < p.Samples:
			v.Reason = fmt.Sprintf("Waiting for stable pressure (%d/%d)", h.count, p.Samples)
		case changed && time.Since(prev.At) < time.Duration(p.CooldownSeconds)*time.Second:
			v.Reason = "Cooldown after previous adjustment"
		case writes >= maxUpdates:
			v.Reason = "Deferred to the next sample"
		default:
			writes++
			available -= max(0, v.Proposed.Memory-v.Current.Memory+(1<<20)-1) >> 20
			if err := c.apply(ctx, cli, info.ID, h, v.Workload, base); err != nil {
				return err
			}
			v.Current = v.Proposed
		}
		h.workloads = append(h.workloads, v.Workload)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	band := h.sample.Pressure
	if over {
		band = "unavailable"
	}
	runtimepolicy.SetGate(info.ID, p, h.sample.At, band, available, extraCPU, extraMem)
	return nil
}

// Consult workload stats only for a proposed hard-memory increase. Exclude
// reclaimable file cache before deciding that the application needs more RAM.
func needsMemory(ctx context.Context, cli engine, id string, limit int64) bool {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	resp, err := cli.ContainerStatsOneShot(ctx, id)
	if err != nil || resp.Body == nil {
		return false
	}
	defer resp.Body.Close()
	var stats container.StatsResponse
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&stats) != nil {
		return false
	}
	m := stats.MemoryStats
	cache, ok := m.Stats["total_inactive_file"]
	if !ok {
		cache = m.Stats["inactive_file"]
	}
	return limit > 0 && m.Limit == uint64(limit) && m.Usage >= cache && m.Usage-cache >= uint64(part(limit, 80))
}
