package runtimepolicy

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/go-units"
)

// ReadAllocation distinguishes absent metadata from an unusable reservation.
// Diagnostics identify the workload without reflecting arbitrary label values.
func ReadAllocation(item container.Summary, info system.Info) (cpu, memory int64, err error) {
	v, err := readAllocation(item, info)
	return v.cpu, v.memory, err
}

func readAllocation(item container.Summary, info system.Info) (allocation, error) {
	raw, ok := item.Labels[Label]
	if !ok {
		return allocation{}, nil
	}
	v, err := parseAllocation(raw)
	if err != nil || v.cpu > int64(info.NCPU)*nano || v.memory > info.MemTotal || v.disk > 1048576*mib {
		name := item.ID[:min(12, len(item.ID))]
		if len(item.Names) > 0 {
			n := strings.TrimPrefix(item.Names[0], "/")
			if len(n) <= 255 && resourceTarget.MatchString(n) {
				name = n
			}
		}
		return allocation{}, fmt.Errorf("invalid or oversized resource allocation for container %q; recreate this workload with valid limits", name)
	}
	return v, nil
}

// A missing or ambiguous CPU setting cannot prove a finite reservation.
func (a *Admission) inspectedCPU(h *container.HostConfig) int64 {
	if h == nil {
		return 0
	}
	cpu, err := CPUCeiling(h.NanoCPUs, h.CPUQuota, h.CPUPeriod)
	if err != nil || cpu > int64(a.info.NCPU)*nano {
		return 0
	}
	return cpu
}

// Only a finite, verifiable Docker configuration permits one-at-a-time
// repair while other allocation labels on the same daemon are unreadable.
// This bound is for comparison only. It never credits available memory.
func (a *Admission) inspectedLimits(h *container.HostConfig) *allocation {
	v := allocation{cpu: a.inspectedCPU(h), memory: h.Memory}
	if v.cpu <= 0 || v.memory <= 0 || v.memory > a.info.MemTotal {
		return nil
	}
	if a.policy.DiskLimitMiB > 0 {
		size, err := units.RAMInBytes(h.StorageOpt["size"])
		if err != nil || size <= 0 {
			return nil
		}
		v.disk = size
	}
	return &v
}

type replica struct {
	allocation
	id      string
	running bool
	live    *container.HostConfig // fresh limits, independent of the reservation
	credit  int64                 // verified resident bytes attributable to this replica
}

type deployment struct {
	revision       int64
	desired        allocation
	predecessor    *recreateReservation
	replacementID  string
	growth         int64
	creditedAt     time.Time
	rollbackMemory int64 // full reservation during a gap between Stop and Start
	rollbackGrowth int64 // incremental bytes if the predecessor restarts
	project        string
	containerID    string
	name           string
	services       map[string]bool
}

// A running predecessor can only be credited against the sample used to
// approve its replacement. A later sample may have observed the predecessor
// stopped and its memory free, before the new replica starts. Protect that
// memory until a measurement taken after the handoff.
func (d *deployment) heldMemory(sample time.Time) int64 {
	if sample.After(d.creditedAt) {
		return max(d.desired.memory, d.rollbackMemory)
	}
	return max(d.growth, d.rollbackGrowth)
}

// DeploymentSnapshot keeps the immutable plans that were pending before
// Docker started listing containers. A lease can close during that call.
// Retain the plans until their labels have been reconciled with the list.
type DeploymentSnapshot struct {
	lifecycles []Quarantine
	plans      []*deployment
}

// SnapshotDeployments must precede ContainerList under the host lock.
func SnapshotDeployments(daemonID string) DeploymentSnapshot {
	_, pending := admissionSnapshot(daemonID)
	s := DeploymentSnapshot{plans: pending}
	registry.Lock()
	defer registry.Unlock()
	for target := range registry.lifecycles[daemonID] {
		s.lifecycles = append(s.lifecycles, *target)
	}
	return s
}

// Pending excludes reservations already counted in the same inventory.
func (s DeploymentSnapshot) Pending(items []container.Summary) (cpu, memory int64) {
	return s.PendingWithAdoptions(items, nil)
}

// PendingWithAdoptions excludes the CPU and RAM of the original container
// only when the same inventory already charges that exact adopted ID.
func (s DeploymentSnapshot) PendingWithAdoptions(items []container.Summary, adopted map[string]Adopted) (cpu, memory int64) {
	for _, d := range s.plans {
		v := d.pending(items)
		if d.predecessor != nil {
			if prior, ok := adopted[d.containerID]; ok {
				v.cpu = max(0, v.cpu-prior.CPU)
				v.memory = max(0, v.memory-prior.Memory)
			}
		}
		cpu += v.cpu
		memory += v.memory
	}
	return cpu, memory
}

// PendingDeployments reports outstanding ceilings for a point-in-time check.
func PendingDeployments(daemonID string, inventory ...[]container.Summary) (cpu, memory int64) {
	var items []container.Summary
	if len(inventory) > 0 {
		items = inventory[0]
	}
	return SnapshotDeployments(daemonID).Pending(items)
}

// A deployment may be partway through Compose Up. Discount the portion that
// is already counted in the Engine inventory exactly once.
func (d *deployment) pending(items []container.Summary) allocation {
	v := d.desired
	if d.predecessor != nil {
		v.cpu = max(v.cpu, d.predecessor.cpu)
		v.memory = max(v.memory, d.rollbackMemory)
	}
	for _, item := range items {
		if d.predecessor != nil {
			// Another container can take the original name while Docker
			// renames the predecessor. Only offset the verified target.
			if d.replacementID == "" || item.ID != d.replacementID {
				continue
			}
		} else if !d.includes(item) {
			continue
		}
		reserved, err := parseAllocation(item.Labels[Label])
		if err != nil {
			continue
		}
		v.cpu = max(0, v.cpu-reserved.cpu)
		v.memory = max(0, v.memory-reserved.memory)
		v.disk = max(0, v.disk-reserved.disk)
	}
	return v
}

func (d *deployment) includes(item container.Summary) bool {
	if d.containerID != "" {
		if item.ID == d.containerID || d.replacementID != "" && item.ID == d.replacementID {
			return true
		}
		return d.name != "" && len(item.Names) > 0 && strings.TrimPrefix(item.Names[0], "/") == d.name
	}
	return d.services[composeService(item, d.project)]
}

// Snapshot the in-progress reservations and spent bytes together, before
// listing Docker allocations. Completion transfers growth into the sample
// ledger under the same mutex, so neither side can miss a concurrent create.
func admissionSnapshot(id string) (*hostGate, []*deployment) {
	registry.Lock()
	defer registry.Unlock()
	var g *hostGate
	if current := registry.gates[id]; current != nil {
		copy := *current
		g = &copy
	}
	var pending []*deployment
	cloned := false
	for d := range registry.deployments[id] {
		pending = append(pending, d)
		if g != nil && d.predecessor != nil {
			// The pending plan already covers the source. Suppress even a
			// stale adoption so the new label cannot be charged on top of it.
			if !cloned {
				g.byContainer = maps.Clone(g.byContainer)
				cloned = true
			}
			delete(g.byContainer, d.containerID)
		}
	}
	return g, pending
}

// ReserveRollbackMemory snapshots the original before ApplyTo changes the
// limits. A running unmanaged ID may be missing from the label-filtered
// inventory. Its full finite limit must fit in case Docker restarts it.
// Unlimited originals have no finite amount to hold or to credit.
func (a *Admission) ReserveRollbackMemory(running bool, host *container.HostConfig) {
	a.wasRunning = running
	if a.gate == nil || !running || host == nil || host.Memory <= 0 {
		return
	}
	a.plan.rollbackMemory = host.Memory
	a.plan.rollbackGrowth = host.Memory
}

// ReserveDeployment transfers a validated budget to a short-lived lease.
// Only the bookkeeping remains under the lock. The caller defers Close to
// release the lease on every return path, including partial Up failures.
func (a *Admission) ReserveDeployment() error {
	if a.trackingOnly {
		return nil
	}
	if a.published != nil || a.release == nil {
		return errors.New("deployment has no active admission")
	}
	// ApplyTo already deducted the target growth from freeBytes. Before
	// Docker Stop, reserve the difference if restarting the old ID costs
	// more. Either outcome can occur, but only one should run.
	if source := a.plan.predecessor; source != nil && a.plan.rollbackMemory == 0 {
		// A newly adopted ID can be absent from the previous inventory.
		// Without verified resident bytes, hold the full inspected limit.
		a.plan.rollbackMemory = source.original.Memory
		a.plan.rollbackGrowth = source.original.Memory
	}
	if a.gate != nil && a.plan.rollbackGrowth > a.requested && a.plan.rollbackGrowth-a.requested > a.freeBytes {
		return errors.New("Docker host memory (minimum available) budget insufficient to restart the previous container")
	}
	registry.Lock()
	defer registry.Unlock()
	active := registry.deployments[a.info.ID]
	for other := range active {
		if (a.plan.project != "" && a.plan.project == other.project) ||
			(a.plan.containerID != "" && a.plan.containerID == other.containerID) {
			return errors.New("a deployment for the same workload is already in progress")
		}
	}
	if active == nil {
		active = make(map[*deployment]struct{})
		registry.deployments[a.info.ID] = active
	}
	if source := a.plan.predecessor; source != nil {
		a.plan.rollbackMemory = max(a.plan.rollbackMemory, source.original.Memory)
	}
	a.plan.growth = a.requested
	if a.gate != nil {
		a.plan.creditedAt = a.gate.sampleAt
		a.plan.revision = a.gate.Revision
	}
	active[&a.plan] = struct{}{}
	a.published = &a.plan
	a.release()
	a.release = nil
	return nil
}

var errReplacement = errors.New("Docker host over budget")

// Compose reconciles each replica by stopping its predecessor before starting
// the new container. Credit only verified resident RAM of this exact service.
// On scale-down, assume the smallest verified amounts to avoid over-credit.
func (a *Admission) chargeReplacement(v allocation, target *container.Resources, copies int64, service string) error {
	if a.plan.containerID != "" {
		service = ""
	}
	old := a.credits[service]
	if a.readReplica != nil && len(old) > 0 {
		if err := a.verifyReplacement(old); err != nil {
			return err
		}
		if err := a.gate.validate(); err != nil {
			return err
		}
	}
	if a.gate != nil && a.gate.overBudget {
		if copies > int64(len(old)) {
			return fmt.Errorf("%w. Only replacement of existing running replicas is allowed", errReplacement)
		}
		for _, prev := range old {
			if !prev.running {
				return fmt.Errorf("%w: replacement must be running. Starting an exited service requires free capacity. Reduce running allocations first or deploy only the running services", errReplacement)
			}
			if err := a.verifyNonExpansion(prev, v, target); err != nil {
				return err
			}
		}
	}
	before := a.remaining
	if err := a.charge(v, copies); err != nil {
		return err
	}
	growth := v.memory * copies
	if a.gate != nil {
		slices.SortFunc(old, func(x, y replica) int { return cmp.Compare(x.credit, y.credit) })
		for _, prev := range old[:min(int64(len(old)), copies)] {
			growth -= min(v.memory, prev.credit)
		}
		if growth > 0 && growth > a.freeBytes {
			a.remaining = before
			return errors.New("memory (minimum available)")
		}
		a.freeBytes -= growth
	}
	if a.plan.containerID != "" && len(old) == 1 && old[0].running {
		// Keep the full allocation for a sample taken during the gap. For
		// the opening sample, Docker restarts the old ID at its inspected
		// limit, which can be lower than its immutable reservation.
		prev := old[0]
		var hard int64
		if prev.live != nil {
			hard = prev.live.Memory
		}
		if hard <= 0 {
			hard = max(prev.memory, a.plan.rollbackMemory)
		}
		if a.repair != nil {
			hard = a.repair.memory
		}
		a.plan.rollbackMemory = max(prev.memory, hard)
		a.plan.rollbackGrowth = max(0, hard-prev.credit)
	}
	delete(a.credits, service)
	a.requested += growth
	return nil
}

// A Compose service can replace any replica, including the most throttled
// one during scale-down. Compare the actual requested CFS ratio before
// rounding. Direct Recreate verifies its own CPU and may carry an unchanged
// label above its starting quota for later recovery.
func (a *Admission) verifyNonExpansion(prev replica, v allocation, target *container.Resources) error {
	if prev.memory > 0 && (prev.live == nil || prev.live.Memory <= 0) {
		return fmt.Errorf("%w. Cannot verify the existing memory limit", errReplacement)
	}
	growth := prev.cpu > 0 && v.cpu > prev.cpu || prev.memory > 0 && v.memory > prev.memory || prev.disk > 0 && v.disk > prev.disk
	if prev.live != nil && prev.live.Memory > 0 && v.memory > prev.live.Memory {
		growth = true
	}
	if a.plan.containerID == "" {
		if prev.live == nil {
			return fmt.Errorf("%w. Cannot verify the existing Compose replica limits", errReplacement)
		}
		cpu, err := CPUCeiling(prev.live.NanoCPUs, prev.live.CPUQuota, prev.live.CPUPeriod)
		if err != nil || cpu > int64(a.info.NCPU)*nano || cpu == 0 && prev.cpu > 0 {
			return fmt.Errorf("%w. Cannot verify the existing CPU limit", errReplacement)
		}
		increased, err := increasingCPU(prev.live, target)
		if err != nil {
			return fmt.Errorf("%w. Cannot verify the existing CPU limit", errReplacement)
		}
		growth = growth || increased
	}
	if growth {
		return fmt.Errorf("%w. A replacement must not increase existing limits", errReplacement)
	}
	return nil
}
