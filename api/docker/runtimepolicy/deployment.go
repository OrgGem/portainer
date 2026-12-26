package runtimepolicy

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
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

type replica struct {
	allocation
	running bool
}

func (r replica) credit() int64 {
	if !r.running {
		return 0
	}
	return r.memory
}

type deployment struct {
	desired     allocation
	growth      int64
	project     string
	containerID string
	name        string
	services    map[string]bool
}

// PendingDeployments reports outstanding ceilings. Provide the same list
// used by the controller to account for replicas Docker has already created.
func PendingDeployments(daemonID string, inventory ...[]container.Summary) (cpu, memory int64) {
	_, pending := admissionSnapshot(daemonID)
	for _, d := range pending {
		v := d.desired
		if len(inventory) > 0 {
			v = d.pending(inventory[0])
		}
		cpu += v.cpu
		memory += v.memory
	}
	return cpu, memory
}

// A deployment may be partway through Compose Up. Discount the portion that
// is already counted in the Engine inventory exactly once.
func (d *deployment) pending(items []container.Summary) allocation {
	v := d.desired
	for _, item := range items {
		if !d.includes(item) {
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
		if item.ID == d.containerID {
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
	for d := range registry.deployments[id] {
		pending = append(pending, d)
	}
	return g, pending
}

// ReserveDeployment transfers a validated budget to a short-lived lease.
// Only the bookkeeping remains under the lock. The caller defers Close to
// release the lease on every return path, including partial Up failures.
func (a *Admission) ReserveDeployment() error {
	if a.published || a.release == nil {
		return errors.New("deployment has no active admission")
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
	a.plan.growth = a.requested
	active[&a.plan] = struct{}{}
	a.published = true
	a.release()
	a.release = nil
	return nil
}

// Compose reconciles each replica by stopping its predecessor before starting
// the new container. Credit only running reservations of this exact service.
// On scale-down, assume the smallest preceding limits to avoid over-credit.
func (a *Admission) chargeReplacement(v allocation, copies int64, service string) error {
	if a.plan.containerID != "" {
		service = ""
	}
	old := a.credits[service]
	if a.gate != nil && a.gate.overBudget {
		if copies > int64(len(old)) {
			return errors.New("over budget: expected a running replacement")
		}
		for _, prev := range old {
			if !prev.running {
				return errors.New("over budget: replacement must be running")
			}
			if prev.cpu > 0 && v.cpu > prev.cpu || prev.memory > 0 && v.memory > prev.memory || prev.disk > 0 && v.disk > prev.disk {
				return errors.New("over budget: replacement must not increase existing limits")
			}
		}
	}
	before := a.remaining
	if err := a.charge(v, copies); err != nil {
		return err
	}
	growth := v.memory * copies
	if a.gate != nil {
		slices.SortFunc(old, func(x, y replica) int { return cmp.Compare(x.credit(), y.credit()) })
		for _, prev := range old[:min(int64(len(old)), copies)] {
			growth -= min(v.memory, prev.credit())
		}
		if growth > 0 && growth > a.freeBytes {
			a.remaining = before
			return errors.New("memory (minimum available)")
		}
		a.freeBytes -= growth
	}
	delete(a.credits, service)
	a.requested += growth
	return nil
}
