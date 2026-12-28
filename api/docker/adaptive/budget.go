package adaptive

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

type hostBudget struct {
	// cpu includes the full baseline of every adopted container, keeping
	// that capacity unavailable to unrelated deployments. spareCPU is the
	// smaller accounting scope used *only* to restore running workloads.
	cpu, memory         int64
	hostCPU, spareCPU   int64
	liveOver            bool
	recoveryMemoryLow   bool
	cpuFull, memoryFull bool
	unboundedCPU        bool
	unboundedName       string
	adopted             map[string]runtimepolicy.Adopted
	invalid             string
}

func (b *hostBudget) over() bool {
	return b.cpuFull || b.unboundedCPU || b.memoryFull || b.invalid != ""
}

func (b *hostBudget) describe() string {
	switch {
	case b.invalid != "":
		return b.invalid + " Check the workload allocation before adding capacity."
	case (b.cpuFull || b.unboundedCPU) && b.memoryFull:
		return "CPU and memory are over budget or unlimited. Reduce allocations or replace unbounded workloads."
	case b.memoryFull:
		return "Memory is over budget or unlimited. Reduce allocations or replace unbounded workloads."
	case b.cpuFull || b.unboundedCPU:
		return "CPU is over budget or unlimited. Reduce allocations or replace unbounded workloads."
	}
	return ""
}

// Compare against remaining capacity before subtracting. Do not sum
// arbitrary-sized quantities or allow one exhausted resource to mask another.
func (b *hostBudget) charge(cpu, memory int64) {
	if cpu < 0 || cpu > b.cpu {
		b.cpuFull = true
	} else {
		b.cpu -= cpu
	}
	if memory < 0 || memory > b.memory {
		b.memoryFull = true
	} else {
		b.memory -= memory
	}
}

func (b *hostBudget) chargeLiveCPU(cpu int64) {
	if cpu > b.spareCPU {
		b.liveOver = true
		b.spareCPU = 0
	} else {
		b.spareCPU -= cpu
	}
}

func (b *hostBudget) adopt(v candidate, h *host, info system.Info) {
	cpu := cpuLimit(v.Current)
	b.chargeLiveCPU(cpu)
	total := int64(info.NCPU) * nanoPerCPU
	if previous, ok := h.Changes[v.ID]; ok && cpu > 0 {
		// Older checkpoints may not have recorded the protective ceiling.
		// Reconstruct it only with an explicit rule on this active adoption.
		if previous.recoveryCPU() == 0 && v.rule.MaxCPUPercent > 0 && previous.Applied == v.Current {
			previous.ProtectedCPU = min(b.hostCPU, part(total, v.rule.MaxCPUPercent))
			h.Changes[v.ID] = previous
		}
		cpu = max(cpu, previous.recoveryCPU())
	}
	mem := v.Current.Memory
	capCPU, capMem := min(cpu, b.hostCPU), mem
	if v.rule.MaxCPUPercent > 0 {
		capCPU = min(b.hostCPU, part(total, v.rule.MaxCPUPercent))
		if cpu > 0 {
			capCPU = min(capCPU, cpu)
		}
	}
	if v.rule.MaxMemoryPercent > 0 {
		capMem = part(info.MemTotal, v.rule.MaxMemoryPercent)
		if mem > 0 {
			capMem = min(capMem, mem)
		}
	}
	b.adopted[v.ID] = runtimepolicy.Adopted{CPU: cpu, Memory: mem, MaxCPU: capCPU, MaxMemory: capMem, Stack: v.Stack, Service: v.Service}
	if cpu <= 0 {
		// Block new commitments while this workload is unbounded. A
		// previously reserved CPU share may still recover on a healthy host.
		b.unboundedCPU = true
		if b.unboundedName == "" || v.Name < b.unboundedName {
			b.unboundedName = v.Name
		}
	}
	if mem <= 0 {
		b.memoryFull = true
	}
	b.charge(cpu, mem)
}

type workloadSnapshot struct {
	inspect     func(string) (container.InspectResponse, error)
	confirmed   map[string]observedLimits
	resolved    []recoverySettlement
	info        system.Info
	handoff     func(portainer.EndpointID, string, string) error
	items       []container.Summary
	deployments runtimepolicy.DeploymentSnapshot
}

// The admission lock prevents a new deployment from starting while planning.
// An existing one may finish during the Docker list request. Capture its
// reservation first so it cannot disappear from both accounting sources.
func (c *Controller) snapshotWorkloads(ctx context.Context, cli engine, h *host, info system.Info) (workloadSnapshot, error) {
	listedAt := time.Now()
	pending := runtimepolicy.SnapshotDeployments(info.ID)
	items, err := cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return workloadSnapshot{}, err
	}
	snapshot := workloadSnapshot{items: items, deployments: pending, info: info, handoff: c.handoff,
		confirmed: make(map[string]observedLimits),
		inspect:   func(id string) (container.InspectResponse, error) { return cli.ContainerInspect(ctx, id) },
	}
	// Recovery proof uses the beginning of this list request. CPU increases
	// still require a recent healthy sample from the current policy owner.
	err = snapshot.checkRecoveries(h, info.ID, listedAt)
	if err != nil && ctx.Err() == nil {
		// No planner writes can follow a failed inventory. Settle the
		// independent, proven records so the bounded scan can progress.
		err = errors.Join(err, c.finishRecoveries(info.ID, h, snapshot))
	}
	return snapshot, err
}

// Count all immutable allocations, including stopped containers, and inspect
// every active adoption. Other workloads use a rotating, bounded batch.
func inventory(ctx context.Context, cli engine, h *host, snapshot workloadSnapshot, info system.Info, limits portainer.RuntimeResourcePolicy, collector string) ([]candidate, hostBudget, error) {
	cpu, mem := runtimepolicy.HostBudget(info, limits, h.Policy)
	b := hostBudget{cpu: cpu, hostCPU: cpu, memory: mem, adopted: map[string]runtimepolicy.Adopted{}}
	b.charge(runtimepolicy.ActiveBuildBudget(info.ID))
	if h.heldMiB > 0 {
		// Do not raise CPU when the remaining RAM cannot cover host reserves.
		reserve := max(int64(h.Policy.MinAvailableMiB), toMiB(part(info.MemTotal, h.Policy.ReserveMemory)))
		b.recoveryMemoryLow = h.availableForGrowth(info.ID)-heldMemory(info.ID, h.sample.At) <= reserve
	}
	h.trackManaged(snapshot.items)
	var adopted, others []candidate
	seen := map[string]bool{}
	for _, v := range snapshot.items {
		seen[v.ID] = true
		c, m, err := runtimepolicy.ReadAllocation(v, info)
		if err != nil {
			if b.invalid == "" {
				b.invalid = err.Error()
			}
			continue
		}
		b.charge(c, m)
		auditOnly := v.State != "running" || infrastructure(v, collector)
		if _, tracked := h.managed[v.ID]; c == 0 && (auditOnly || tracked) {
			continue
		}
		w, r := workload(v, h.Policy)
		row := candidate{Workload: w, rule: r, cpu: c, mem: m, auditOnly: auditOnly, deploying: snapshot.deployments.Covers(v) || h.heldIDs[v.ID]}
		if !w.Managed && r.Adopt {
			adopted = append(adopted, row)
		} else {
			others = append(others, row)
		}
	}
	// Builders, pending deployments and all immutable labels (even stopped
	// containers) keep their full reservations. Only actively verified
	// adoptions may share the remainder for bounded CPU recovery.
	b.spareCPU, b.liveOver = max(0, b.cpu), b.cpuFull
	for id := range h.Changes {
		if !seen[id] {
			delete(h.Changes, id)
		}
	}
	for id := range h.retries {
		if !seen[id] {
			delete(h.retries, id)
		}
	}
	if len(adopted) > maxInspect && enforcing(h.Policy) {
		return nil, b, errors.New("too many simultaneous adoptions")
	}
	if len(adopted) > maxInspect {
		b.invalid = "Too many active adoptions to verify."
	}
	batch := adopted[:min(len(adopted), maxInspect)]
	// At the exact adoption limit keep one extra inspection for the
	// rotating pool. Every adoption must still be verified on every pass.
	n := min(max(1, maxInspect-len(batch)), len(others))
	for i := 0; i < n; i++ {
		batch = append(batch, others[(h.cursor+i)%len(others)])
	}
	if len(others) > 0 {
		h.cursor = (h.cursor + n) % len(others)
	}
	if n < len(others) {
		h.message += " Showing a rotating batch of running workloads."
	}
	rows := batch[:0]
	for _, v := range batch {
		// Reuse the verified recovery read. Stopped containers still
		// reserve their label but are never candidates for adjustments.
		observed, ok := snapshot.observeCandidate(v, h.managed[v.ID])
		if v.Managed {
			switch {
			case !ok:
				h.markManaged(v.ID, unknownLimit)
			case !fitsAllocation(observed.limits, v.cpu, v.mem):
				h.markManaged(v.ID, limitDrift)
			default:
				h.markManaged(v.ID, "")
			}
		}
		if v.auditOnly {
			continue
		}
		if !ok {
			if v.rule.Adopt && !v.Managed {
				return nil, b, errors.New("adopted container changed")
			}
			continue
		}
		v.Current, v.process = observed.limits, observed.process
		if v.Managed && h.managed[v.ID].problem != "" {
			// Retain the actual values for the UI. Never reduce hard RAM
			// automatically to force a workload back inside its label.
			rows = append(rows, v)
			continue
		}
		if v.Managed || v.rule.Adopt {
			if _, err := runtimepolicy.CPUCeiling(v.Current.NanoCPUs, v.Current.CPUQuota, v.Current.CPUPeriod); err != nil {
				return nil, b, err
			}
		}
		h.resolveIntent(v.ID, v.Current)
		if !v.Managed && v.rule.Adopt {
			b.adopt(v, h, info)
			a := b.adopted[v.ID]
			if v.deploying {
				// The predecessor may still be throttled. Hold the full
				// baseline before discounting its share of the pending plan.
				b.chargeLiveCPU(max(0, a.CPU-cpuLimit(v.Current)))
			}
			v.cpu = a.MaxCPU
			v.mem = a.MaxMemory
		}
		rows = append(rows, v)
	}
	if b.invalid == "" {
		b.invalid = h.managedWarning()
	}
	// Only now do we know which adopted originals are still running.
	pendingCPU, pendingMemory := snapshot.deployments.PendingWithAdoptions(snapshot.items, b.adopted)
	b.charge(pendingCPU, pendingMemory)
	b.chargeLiveCPU(pendingCPU)
	if b.unboundedCPU && h.sample.Pressure == "normal" {
		// Apply explicitly configured first ceilings before discretionary
		// adjustments. Verify them in a later inventory before reusing capacity.
		priority := func(v candidate) int {
			if !v.Managed && v.rule.Adopt && v.rule.MaxCPUPercent > 0 && cpuLimit(v.Current) == 0 {
				return 0
			}
			return 1
		}
		slices.SortStableFunc(rows, func(a, b candidate) int { return cmp.Compare(priority(a), priority(b)) })
	} else if b.cpuFull && h.sample.Pressure == "normal" {
		prioritizeRecovery(rows)
	}
	return rows, b, ctx.Err()
}

func (v candidate) ceilings(info system.Info, limits portainer.RuntimeResourcePolicy, p runtimepolicy.AdaptivePolicy) (int64, int64) {
	if !v.Managed {
		return v.cpu, v.mem
	}
	limits = runtimepolicy.PlannedRuntimePolicy(limits, p)
	cpu, mem := runtimepolicy.HostBudget(info, limits, p)
	total := int64(info.NCPU) * nanoPerCPU
	cpu = ceiling(min(cpu, v.cpu, part(total, limits.CPUPercent)), total, 0, v.rule.MaxCPUPercent)
	return cpu, max(1, min(v.mem, mem, part(info.MemTotal, limits.MemoryPercent)))
}

// Rollback and the periodic planner both respect the lower of the startup
// ceiling and free RAM after reserving unresolved workloads.
func (h *host) availableForGrowth(id string) int64 {
	available := runtimepolicy.AvailableForGrowth(id, h.sample.At, h.sample.AvailableMiB)
	return min(available, max(0, h.sample.AvailableMiB-h.heldMiB))
}

// Return a conservative MiB estimate, reserving space for pending operations.
func heldMemory(id string, at time.Time) int64 {
	_, build := runtimepolicy.ActiveBuildBudget(id)
	pending := runtimepolicy.PendingMemory(id, at)
	if build < 0 || pending < 0 || build > math.MaxInt64-pending {
		return math.MaxInt64 >> 20
	}
	return toMiB(build + pending)
}

func toMiB(n int64) int64 {
	if n <= 0 {
		return 0
	}
	return 1 + ((n - 1) >> 20)
}

// Preserve the existing rotation within a priority class. The profiles use
// descending Docker CPU shares from critical through background.
func prioritizeRecovery(rows []candidate) {
	slices.SortStableFunc(rows, func(a, b candidate) int {
		return cmp.Compare(profiles[b.Priority].shares, profiles[a.Priority].shares)
	})
}

func (b hostBudget) recoveryReason(managed bool) string {
	if b.recoveryMemoryLow {
		return "CPU recovery paused while RAM is reserved for pending Recreate operations."
	}
	if b.invalid != "" {
		return "CPU recovery paused. Repair invalid workload allocations first."
	}
	if b.unboundedCPU && !managed {
		return "CPU recovery is waiting for a verified finite limit on adopted container " + b.unboundedName + ". Set a maximum CPU rule or a manual limit, then wait for a fresh sample."
	}
	return "CPU recovery limited by the remaining host budget"
}

// Restrict a proposed increase without undoing other independent adjustments.
// A managed workload's ceiling was already charged in full. Never reuse a
// decrease from this pass until Docker confirms it in a subsequent inventory.
func (b hostBudget) limitRecovery(w *Workload) bool {
	current, target := cpuLimit(w.Current), cpuLimit(w.Proposed)
	if current == 0 || target <= current {
		return false
	}
	if b.invalid != "" || b.liveOver || b.recoveryMemoryLow || b.unboundedCPU && !w.Managed {
		w.Proposed.NanoCPUs = w.Current.NanoCPUs
		w.Proposed.CPUQuota = w.Current.CPUQuota
		return true
	}
	if w.Managed || target-current <= b.spareCPU {
		return false
	}
	w.Proposed.setCPU(current + b.spareCPU)
	return true
}

// Debit even an unconfirmed write. A lost response can still mean Docker
// accepted the higher limit.
func (b *hostBudget) reserveRecovery(w Workload) {
	if current := cpuLimit(w.Current); !w.Managed && current > 0 {
		b.spareCPU -= max(0, cpuLimit(w.Proposed)-current)
	}
}
