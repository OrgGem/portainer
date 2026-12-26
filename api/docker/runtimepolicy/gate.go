package runtimepolicy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
)

// The controller publishes immutable snapshots. Docker Local and Agent aliases
// share a gate because the key is the daemon ID, never the endpoint URL.
type hostGate struct {
	policy       AdaptivePolicy
	sampleAt     time.Time
	pressure     string
	availableMiB int64
	adopted      allocation
	changed      chan struct{}
	spent        int64
	lastCommit   time.Time
}

type buildLease struct {
	budget allocation
	users  int
}

var registry = struct {
	sync.Mutex
	gates  map[string]*hostGate
	builds map[string]buildLease
}{gates: make(map[string]*hostGate), builds: make(map[string]buildLease)}

// SetGate includes optional reservations for adopted containers without
// allocation labels, expressed as total nanoCPUs and bytes respectively.
func SetGate(daemonID string, policy AdaptivePolicy, sampleAt time.Time, pressure string, availableMiB int64, extra ...int64) {
	if daemonID == "" {
		return
	}
	if policy.Mode != "static" && policy.Mode != "hybrid" {
		RemoveGate(daemonID)
		return
	}
	policy.Rules = slices.Clone(policy.Rules)
	g := &hostGate{policy: policy, sampleAt: sampleAt, pressure: pressure, availableMiB: availableMiB, changed: make(chan struct{})}
	if len(extra) >= 2 {
		g.adopted = allocation{cpu: extra[0], memory: extra[1]}
	}
	registry.Lock()
	defer registry.Unlock()
	if old := registry.gates[daemonID]; old != nil {
		// The controller can collect counters before it acquires the
		// admission lock. Do not discard allocations made since that read.
		if !sampleAt.After(old.sampleAt) || !sampleAt.After(old.lastCommit) {
			g.spent = old.spent
			g.lastCommit = old.lastCommit
		}
		close(old.changed)
	}
	registry.gates[daemonID] = g
}

func RemoveGate(daemonID string) {
	registry.Lock()
	defer registry.Unlock()
	if old := registry.gates[daemonID]; old != nil {
		close(old.changed)
		delete(registry.gates, daemonID)
	}
}

// HasGates avoids Docker info calls when all hosts inherit or only observe.
func HasGates() bool {
	registry.Lock()
	defer registry.Unlock()
	return len(registry.gates) != 0
}

func currentGate(daemonID string) *hostGate {
	registry.Lock()
	defer registry.Unlock()
	g := registry.gates[daemonID]
	if g == nil {
		return nil
	}
	snapshot := *g
	return &snapshot
}

// ActiveBuildBudget reports the shared BuildKit cgroup once across all slots.
func ActiveBuildBudget(daemonID string) (cpuNano, memory int64) {
	registry.Lock()
	defer registry.Unlock()
	b := registry.builds[daemonID].budget
	return b.cpu, b.memory
}

// Commit debits the free-memory observation until a newer one arrives.
// Use the server's accounting rather than comparing wall clocks with an
// Agent host. Docker labels remain authoritative for aggregate quotas.
func (a *Admission) Commit() {
	if a.gate == nil || a.requested == 0 {
		return
	}
	registry.Lock()
	defer registry.Unlock()
	if g := registry.gates[a.info.ID]; g != nil {
		g.spent += a.requested
		g.lastCommit = time.Now()
	}
	a.requested = 0
}

// Allocation returns the immutable ceilings, not the current dynamic limits.
func Allocation(labels map[string]string) (cpuNano, memory int64, ok bool) {
	a, err := parseAllocation(labels[Label])
	return a.cpu, a.memory, err == nil
}

// LockHost serializes controller writes, builder reservations and admissions.
// A controller must not hold this while waiting for a fresh sample.
func LockHost(ctx context.Context, daemonID string) (release func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	value, _ := hostLocks.LoadOrStore(daemonID, make(chan struct{}, 1))
	lock := value.(chan struct{})
	select {
	case lock <- struct{}{}:
		return sync.OnceFunc(func() { <-lock }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (g *hostGate) validate() error {
	if err := g.policy.Validate(); err != nil {
		return err
	}
	if g.adopted.cpu < 0 || g.adopted.memory < 0 {
		return errors.New("invalid adopted runtime reservations")
	}
	switch g.pressure {
	case "normal", "elevated", "high", "critical":
	default:
		return errors.New("host resource measurements unavailable; retry after monitoring recovers")
	}
	if age := time.Since(g.sampleAt); age < -5*time.Second || age > time.Duration(2*g.policy.IntervalSeconds+15)*time.Second {
		return errors.New("stale host resource measurements; retry after the next sample")
	}
	return nil
}

func (g *hostGate) effectivePolicy(p portainer.RuntimeResourcePolicy) portainer.RuntimeResourcePolicy {
	p = p.Normalized()
	p.Enabled = true
	p.HostCPUPercent = min(p.HostCPUPercent, 100-g.policy.ReserveCPU)
	p.HostMemoryPercent = min(p.HostMemoryPercent, 100-g.policy.ReserveMemory)
	p.CPUPercent = min(p.CPUPercent, p.HostCPUPercent)
	p.MemoryPercent = min(p.MemoryPercent, p.HostMemoryPercent)
	return p
}

// Legacy Compose and direct Docker builds cannot guarantee a shared cgroup
// budget. Builds on hosts in Observe Only retain their existing behaviour.
func CheckUnmanagedBuild(ctx context.Context, cli Client) error {
	if !HasGates() {
		return nil
	}
	info, err := cli.Info(ctx)
	if err != nil {
		return fmt.Errorf("cannot identify Docker build host: %w", err)
	}
	if info.ID == "" {
		return errors.New("cannot identify Docker build host")
	}
	if currentGate(info.ID) != nil {
		return errors.New("host resource protection requires a managed Compose builder; disable legacy builds in Settings and build through a Compose stack")
	}
	return nil
}

// WaitBuild delays BuildKit before any builder-specific Docker calls. Never
// sleep with the admission lock held. Repeated high samples must not extend
// the deadline, and every publication wakes pending builders.
func WaitBuild(ctx context.Context, daemonID string) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("waiting for host pressure to fall before building: %w", err)
		}
		g := currentGate(daemonID)
		if g == nil {
			return nil
		}
		if err := g.validate(); err != nil {
			return err
		}
		if g.policy.Mode != "hybrid" || (g.pressure != "high" && g.pressure != "critical") {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-g.changed:
		}
	}
}

// ReserveBuild is called at the head of the managed build queue. One shared
// BuildKit container serves concurrent slots, so charge its limits only once.
func ReserveBuild(ctx context.Context, cli Client, info system.Info, p portainer.RuntimeResourcePolicy, cpuNano, memory int64) (func(), error) {
	a, err := beginOnHost(ctx, cli, info, p, true)
	if err != nil {
		return nil, err
	}
	budget := allocation{cpu: cpuNano, memory: memory}
	if a != nil {
		defer a.Close()
		if err := a.chargeExisting(); err != nil {
			return nil, err
		}
		if cpuNano <= 0 || memory <= 0 {
			return nil, errors.New("missing managed builder CPU or memory limit")
		}
		if err := a.chargeNew(budget, 1); err != nil {
			return nil, fmt.Errorf("managed builder exceeds remaining host budget; lower build limits in Settings: %w", err)
		}
	}
	// Track active builds even before enabling a gate. A new policy must
	// account for jobs already running when the administrator enables it.
	registry.Lock()
	defer registry.Unlock()
	if a == nil && registry.gates[info.ID] != nil {
		return nil, errors.New("host protection changed during builder setup; retry the build")
	}
	lease := registry.builds[info.ID]
	if lease.users > 0 && lease.budget != budget {
		return nil, errors.New("another build is using a different host budget")
	}
	lease.users++
	lease.budget = budget
	registry.builds[info.ID] = lease
	return sync.OnceFunc(func() {
		registry.Lock()
		defer registry.Unlock()
		b := registry.builds[info.ID]
		b.users--
		if b.users == 0 {
			delete(registry.builds, info.ID)
		} else {
			registry.builds[info.ID] = b
		}
	}), nil
}

// PendingMemory returns reservations not yet reflected in the sampled
// MemAvailable. The caller holds LockHost across planning and verification.
func PendingMemory(daemonID string, sample time.Time) int64 {
	g := currentGate(daemonID)
	if g != nil && (!sample.After(g.sampleAt) || !sample.After(g.lastCommit)) {
		return g.spent
	}
	return 0
}
