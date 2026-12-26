package adaptive

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

type hostBudget struct {
	cpu, memory         int64
	cpuFull, memoryFull bool
	unboundedCPU        bool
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

func (b *hostBudget) adopt(v candidate, h *host, info system.Info) {
	cpu := cpuLimit(v.Current)
	if previous, ok := h.Changes[v.ID]; ok && cpu > 0 {
		// Charge the reserved baseline, not the throttled value. This
		// ensures recovery cannot consume another deployment's capacity.
		cpu = max(cpu, cpuLimit(previous.Original))
	}
	mem := v.Current.Memory
	total := int64(info.NCPU) * nanoPerCPU
	capCPU, capMem := cpu, mem
	if v.rule.MaxCPUPercent > 0 {
		capCPU = part(total, v.rule.MaxCPUPercent)
		if cpu > 0 {
			if cp, ok := h.Changes[v.ID]; ok && cpuLimit(cp.Original) == 0 {
				cpu = max(cpu, capCPU)
			}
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
	}
	if mem <= 0 {
		b.memoryFull = true
	}
	b.charge(cpu, mem)
}

// Count all immutable allocations, including stopped containers, and inspect
// every active adoption. Other workloads use a rotating, bounded batch.
func inventory(ctx context.Context, cli engine, h *host, items []container.Summary, info system.Info, limits portainer.RuntimeResourcePolicy, collector string) ([]candidate, hostBudget, error) {
	cpu, mem := runtimepolicy.HostBudget(info, limits, h.Policy)
	b := hostBudget{cpu: cpu, memory: mem, adopted: map[string]runtimepolicy.Adopted{}}
	b.charge(runtimepolicy.ActiveBuildBudget(info.ID))
	b.charge(runtimepolicy.PendingDeployments(info.ID, items))
	var adopted, others []candidate
	seen := map[string]bool{}
	for _, v := range items {
		seen[v.ID] = true
		c, m, err := runtimepolicy.ReadAllocation(v, info)
		if err != nil {
			if b.invalid == "" {
				b.invalid = err.Error()
			}
			continue
		}
		b.charge(c, m)
		if v.State != "running" || infrastructure(v, collector) {
			continue
		}
		w, r := workload(v, h.Policy)
		row := candidate{Workload: w, rule: r, cpu: c, mem: m}
		if !w.Managed && r.Adopt {
			adopted = append(adopted, row)
		} else {
			others = append(others, row)
		}
	}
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
	rows := batch[:0]
	for _, v := range batch {
		ins, err := cli.ContainerInspect(ctx, v.ID)
		if err != nil || !running(ins) || ins.ID != v.ID {
			if v.rule.Adopt && !v.Managed {
				return nil, b, errors.New("adopted container changed")
			}
			continue
		}
		v.Current = LimitsFrom(ins.HostConfig)
		h.resolveIntent(v.ID, v.Current)
		if !v.Managed && v.rule.Adopt {
			b.adopt(v, h, info)
			a := b.adopted[v.ID]
			v.cpu = a.MaxCPU
			v.mem = a.MaxMemory
		}
		rows = append(rows, v)
	}
	return rows, b, ctx.Err()
}

func (v candidate) ceilings(info system.Info, limits portainer.RuntimeResourcePolicy, p runtimepolicy.AdaptivePolicy) (int64, int64) {
	if !v.Managed {
		return v.cpu, v.mem
	}
	cpu, mem := runtimepolicy.HostBudget(info, limits, p)
	return min(v.cpu, cpu, part(int64(info.NCPU)*nanoPerCPU, limits.CPUPercent)), max(1, min(v.mem, mem, part(info.MemTotal, limits.MemoryPercent)))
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

func (b hostBudget) canRestoreCPU(info system.Info, h *host, global portainer.RuntimeResourcePolicy, w Workload, rule runtimepolicy.Rule, cp checkpoint) bool {
	if b.cpuFull || b.invalid != "" || h.sample.Pressure != "normal" || time.Since(h.sample.At) > time.Duration(h.Policy.IntervalSeconds+15)*time.Second {
		return false
	}
	original := cpuLimit(cp.Original)
	total := int64(info.NCPU) * nanoPerCPU
	hostCap, _ := runtimepolicy.HostBudget(info, global, h.Policy)
	bound := ceiling(hostCap, total, 0, rule.MaxCPUPercent)
	if w.Managed {
		return original <= min(bound, part(total, global.CPUPercent))
	}
	adopted, ok := b.adopted[w.ID]
	return ok && original <= min(bound, adopted.MaxCPU)
}
