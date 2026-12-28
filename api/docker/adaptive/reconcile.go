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

var errHostBusy = errors.New("Docker host currently busy")

const (
	maxInspect = 48
	maxUpdates = 6
)

func (c *Controller) sample(ctx context.Context, id string, h *host) (err error) {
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
	if enforcing(h.Policy) && !s.At.After(h.enforcedSince) {
		return errors.New("waiting for a new host sample after enabling resource protection")
	}
	if s.Pressure == "unavailable" || !s.At.After(h.sample.At) || !u.SourceSampledAt.IsZero() && u.SourceSampledAt.Equal(h.sourceAt) {
		return errors.New("missing or stale Linux host counters")
	}
	limits, err := c.limits(ep)
	if err != nil {
		return err
	}
	collector, err := c.collector(ep.ID, info.ID)
	if err != nil {
		return err
	}
	if enforcing(h.Policy) {
		release, ok := runtimepolicy.TryLockHost(id)
		if !ok {
			return errHostBusy
		}
		defer release()
		// Invalidate the previous sample before releasing the daemon
		// lock, even when a later planning or write check fails.
		defer func() {
			if err != nil {
				runtimepolicy.SetGate(id, h.Policy, time.Time{}, "unavailable", 0)
			}
		}()
		if runtimepolicy.WaitingForDeployments(id, s.At) {
			return errAwaitingDeployment
		}
	}
	snapshot, err := c.snapshotWorkloads(ctx, cli, h, info)
	if err != nil {
		return err
	}
	if h.sample.Pressure != s.Pressure {
		h.event("Host", "pressure", fmt.Sprintf("%s · CPU %.1f%% · RAM %.1f%% · %d MiB available", s.Pressure, s.CPU, s.Memory, s.AvailableMiB))
	}
	h.oom = u.OOMKills
	if s.At.Sub(h.sample.At) > time.Duration(h.Policy.IntervalSeconds+45)*time.Second {
		h.healthySince = time.Time{}
	}
	h.sample = s
	h.sourceAt = u.SourceSampledAt
	h.recordPressure(s.Pressure)
	h.message = ""
	if s.Pressure != "normal" {
		h.message = "Host pressure is " + s.Pressure + ". "
	}
	if s.OOMKills > 0 {
		h.message += fmt.Sprintf("%d OOM kill(s) detected, including possible container-local events. ", s.OOMKills)
		h.event("Host", "memory", h.message)
	}
	if h.Policy.Mode == "observe" {
		h.message += "Observe Only. No Docker updates or additional admission restrictions."
	}
	if c.protectMemory(ctx, ep, cli, info, h, snapshot, collector) {
		// Do not publish a pre-stop inventory or allow growth during an incident.
		runtimepolicy.SetGate(id, h.Policy, time.Time{}, "unavailable", 0)
		h.workloads = nil
		h.message += " " + h.protection.Message
		return nil
	}
	return c.reconcile(ctx, cli, info, h, snapshot, limits.Normalized(), collector)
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
	rule      runtimepolicy.Rule
	cpu, mem  int64
	deploying bool
	auditOnly bool
	process   processIdentity
}

func cpuLimit(l Limits) int64 {
	cpu, _ := runtimepolicy.CPUCeiling(l.NanoCPUs, l.CPUQuota, l.CPUPeriod)
	return cpu
}

func (c *Controller) reconcile(ctx context.Context, cli engine, info system.Info, h *host, snapshot workloadSnapshot, limits portainer.RuntimeResourcePolicy, collector string) error {
	p := h.Policy
	rows, budget, err := inventory(ctx, cli, h, snapshot, info, limits, collector)
	if err != nil {
		return err
	}
	// A pending Recreate or resource write still needs an inventory to
	// settle its intent. While memory is low it must never open admission or
	// permit a growth update based on the previous sample.
	if h.MemoryState.Incident && p.Mode == "hybrid" && p.MemoryProtection != nil && p.MemoryProtection.Mode == "enforce" {
		h.workloads = nil
		runtimepolicy.SetGate(info.ID, p, time.Time{}, "unavailable", 0)
		h.message += " " + h.protection.Message
		return c.finishRecoveries(info.ID, h, snapshot)
	}
	if budget.over() {
		h.message += " " + budget.describe()
		h.event("Host", "budget", budget.describe())
	}
	h.workloads = []Workload{}
	available := h.sample.AvailableMiB
	if enforcing(p) {
		available = h.availableForGrowth(info.ID)
		if h.heldMiB > 0 {
			h.message += fmt.Sprintf(" %d MiB of RAM reserved for pending Recreate verification.", h.heldMiB)
		} else if available < h.sample.AvailableMiB {
			h.message += " RAM available for new allocations is temporarily capped during application startup."
		}
	}
	held := heldMemory(info.ID, h.sample.At)
	band, streak := h.decisionPressure()
	reads, writes := 0, 0
	for _, v := range rows {
		if runtimepolicy.IsQuarantined(info.ID, v.ID) {
			v.Proposed = v.Current
			v.Reason = "Quarantined. Manual release required."
			h.workloads = append(h.workloads, v.Workload)
			continue
		}
		if v.Managed && h.managed[v.ID].problem != "" {
			v.Proposed = v.Current
			v.Reason = "Docker limits do not match the managed allocation. Review the limits before adding capacity."
			h.workloads = append(h.workloads, v.Workload)
			continue
		}
		base := v.Current
		prev, changed := h.Changes[v.ID]
		if changed {
			base = prev.Original
		}
		s := h.sample
		s.Pressure = band
		s.AvailableMiB = max(0, available-held)
		maxCPU, maxMem := v.ceilings(info, limits, p)
		v.Adopted = !v.Managed && v.rule.Adopt
		if v.Adopted || v.Managed {
			v.OriginalCPU = cpuLimit(base)
			if v.OriginalCPU > 0 {
				maxCPU = min(maxCPU, v.OriginalCPU)
			}
			v.ProtectedCPU = maxCPU
		}
		options := p
		if budget.memoryFull || budget.invalid != "" {
			options.MemoryGrowth = false
		}
		v.Proposed, v.Reason = Plan(options, v.rule, s, info, v.Current, base, maxCPU, maxMem, v.Managed)
		if v.Proposed.Memory > v.Current.Memory {
			if reads >= maxUpdates || !needsMemory(ctx, cli, v.ID, v.Current.Memory, h.sample.pageSize) {
				options.MemoryGrowth = false
				v.Proposed, v.Reason = Plan(options, v.rule, s, info, v.Current, base, maxCPU, maxMem, v.Managed)
				v.Reason += ". Growth needs a verified working set of at least 80%."
			}
			reads++
		}
		if budget.limitRecovery(&v.Workload) {
			v.Reason = budget.recoveryReason(v.Managed)
		}
		if budget.memoryFull || budget.invalid != "" {
			v.Proposed.MemoryReservation = min(v.Proposed.MemoryReservation, v.Current.MemoryReservation)
		}
		switch {
		case h.heldIDs[v.ID]:
			v.Proposed = v.Current
			v.Reason = "Waiting for Recreate verification. Capacity for this workload is reserved."
		case v.deploying:
			v.Proposed = v.Current
			v.Reason = "Deployment in progress. Waiting for a fresh inventory."
		case changed && (prev.CPUOnly || prev.Applied != v.Current):
			v.Proposed = v.Current
			v.Reason = "Limits changed outside the controller. Review manually."
		case v.Proposed == v.Current:
		case p.Mode == "observe":
			budget.reserveRecovery(v.Workload)
			available -= toMiB(v.Proposed.Memory - v.Current.Memory)
		case p.Mode != "hybrid":
		case streak < p.Samples:
			v.Reason = fmt.Sprintf("Waiting for sustained pressure (%d/%d)", streak, p.Samples)
		case changed && time.Since(prev.At) < time.Duration(p.CooldownSeconds)*time.Second:
			v.Reason = "Cooldown after previous adjustment"
		case time.Now().Before(h.retries[v.ID].next):
			v.Reason = "Waiting to retry the previous Docker update"
		case writes >= maxUpdates:
			v.Reason = "Deferred to the next sample"
		default:
			writes++
			budget.reserveRecovery(v.Workload)
			available -= toMiB(v.Proposed.Memory - v.Current.Memory)
			if err := c.apply(ctx, cli, info.ID, h, &v, base); err != nil {
				return err
			}
		}
		h.workloads = append(h.workloads, v.Workload)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.finishRecoveries(info.ID, h, snapshot); err != nil {
		return err
	}
	h.captureCapacity(info, limits, budget, available-held)
	meta := c.gateContext(info.ID, h, info.MemTotal)
	meta.CaptureHolds(h.heldIDs, snapshot.items)
	runtimepolicy.SetPlannedHostGate(info.ID, p, h.sample.At, h.sample.Pressure, h.sample.AvailableMiB, available, h.sample.pageSize, budget.adopted, budget.over(), budget.invalid, meta)
	return nil
}

// Consult workload stats only for a proposed hard-memory increase. Exclude
// reclaimable file cache before deciding that the application needs more RAM.
func needsMemory(ctx context.Context, cli engine, id string, limit int64, pageSize int) bool {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	resp, err := cli.ContainerStatsOneShot(ctx, id)
	if err != nil || resp.Body == nil {
		return false
	}
	defer resp.Body.Close()
	var stats container.StatsResponse
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&stats) != nil || ctx.Err() != nil || (stats.ID != "" && stats.ID != id) {
		return false
	}
	m := stats.MemoryStats
	if !runtimepolicy.MatchesMemoryLimit(limit, m.Limit, pageSize) || m.Usage > m.Limit {
		return false
	}
	cache, ok := m.Stats["total_inactive_file"]
	if !ok {
		cache = m.Stats["inactive_file"]
	}
	// ceil(80% of the effective limit), without overflowing on large limits.
	return m.Usage >= cache && m.Usage-cache >= m.Limit-m.Limit/5
}
