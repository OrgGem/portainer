package runtimepolicy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
)

// Adopted describes an explicitly selected workload with no allocation label.
type Adopted struct {
	CPU, Memory       int64 // nanoCPUs and bytes reserved, zero denotes unlimited
	MaxCPU, MaxMemory int64 // applicable manual ceilings
	Stack, Service    string
}

// Local and Agent aliases use the same immutable snapshot, keyed by daemon.
type hostGate struct {
	GateContext
	policy       AdaptivePolicy
	sampleAt     time.Time
	pressure     string
	availableMiB int64
	pageSize     int
	adopted      allocation
	byContainer  map[string]Adopted
	overBudget   bool
	diagnostic   string
	changed      chan struct{}
	memoryAccount
}

type buildLease struct {
	budget allocation
	users  int
}

var registry = struct {
	sync.Mutex
	lifecycles  map[string]map[*Quarantine]struct{}
	quarantines map[string][]Quarantine
	gates       map[string]*hostGate
	observing   map[string]bool
	unmetered   map[string]int
	waitFor     map[string]time.Time
	suspended   map[string]*memoryAccount
	builds      map[string]buildLease
	deployments map[string]map[*deployment]struct{}
}{
	deployments: make(map[string]map[*deployment]struct{}),
	lifecycles:  make(map[string]map[*Quarantine]struct{}),
	quarantines: make(map[string][]Quarantine),
	gates:       make(map[string]*hostGate),
	observing:   make(map[string]bool),
	unmetered:   make(map[string]int),
	waitFor:     make(map[string]time.Time),
	suspended:   make(map[string]*memoryAccount),
	builds:      make(map[string]buildLease),
}

// SetGate includes optional reservations for adopted containers without
// allocation labels, expressed as total nanoCPUs and bytes respectively.
func SetGate(daemonID string, policy AdaptivePolicy, sampleAt time.Time, pressure string, availableMiB int64, extra ...int64) {
	var reserved allocation
	if len(extra) >= 2 {
		reserved = allocation{cpu: extra[0], memory: extra[1]}
	}
	publish(daemonID, &hostGate{policy: policy, sampleAt: sampleAt, pressure: pressure, availableMiB: availableMiB, adopted: reserved}, availableMiB)
}

// SetHostGate preserves the measured pressure independently of the allocation
// decision. The exact adopted IDs are necessary to admit bounded replacements.
func SetHostGate(daemonID string, policy AdaptivePolicy, sampleAt time.Time, pressure string, availableMiB int64, adopted map[string]Adopted, overBudget bool, diagnostic ...string) {
	var reason string
	if len(diagnostic) > 0 {
		reason = diagnostic[0]
	}
	SetMeasuredHostGate(daemonID, policy, sampleAt, pressure, availableMiB, 0, adopted, overBudget, reason)
}

// SetMeasuredHostGate publishes the page size with the same host measurement
// used to verify any replacement memory credits.
func SetMeasuredHostGate(daemonID string, policy AdaptivePolicy, sampleAt time.Time, pressure string, availableMiB int64, pageSize int, adopted map[string]Adopted, overBudget bool, diagnostic string) {
	SetPlannedHostGate(daemonID, policy, sampleAt, pressure, availableMiB, availableMiB, pageSize, adopted, overBudget, diagnostic)
}

// SetPlannedHostGate commits both the raw reading and the lower amount left
// by the planner. Only the raw reading can initialize a startup ceiling.
func SetPlannedHostGate(daemonID string, policy AdaptivePolicy, sampleAt time.Time, pressure string, measuredMiB, availableMiB int64, pageSize int, adopted map[string]Adopted, overBudget bool, diagnostic string, meta ...GateContext) {
	var callbacks GateContext
	if len(meta) > 0 {
		callbacks = meta[0]
	}
	for _, entry := range adopted {
		if entry.CPU <= 0 || entry.Memory <= 0 {
			overBudget = true
		}
	}
	publish(daemonID, &hostGate{policy: policy, sampleAt: sampleAt, pressure: pressure, availableMiB: availableMiB,
		pageSize: pageSize, byContainer: maps.Clone(adopted), overBudget: overBudget, diagnostic: diagnostic, GateContext: callbacks}, measuredMiB)
}

func AdoptedLimits(daemonID, id string) (Adopted, bool) {
	if g := currentGate(daemonID); g != nil {
		v, ok := g.byContainer[id]
		return v, ok
	}
	return Adopted{}, false
}

func publish(daemonID string, g *hostGate, measuredMiB int64) {
	if daemonID == "" {
		return
	}
	if g.policy.Mode != "static" && g.policy.Mode != "hybrid" {
		suspendGate(daemonID, g.policy.Mode == "observe")
		return
	}
	g.policy.Rules = slices.Clone(g.policy.Rules)
	g.changed = make(chan struct{})
	valid := g.validate() == nil
	registry.Lock()
	defer registry.Unlock()
	delete(registry.observing, daemonID)
	if account := accountFor(daemonID); account != nil {
		g.memoryAccount = *account
	}
	delete(registry.suspended, daemonID)
	// An unavailable gate still rejects admissions. Deployments already
	// approved can finish while closed and must debit the last real sample.
	if valid {
		g.recordSample(g.sampleAt, measuredMiB, g.availableMiB)
		applyRecreateOutcomes(daemonID, g)
	}
	if old := registry.gates[daemonID]; old != nil {
		close(old.changed)
	}
	registry.gates[daemonID] = g
}

func RemoveGate(daemonID string) { suspendGate(daemonID, false) }

func suspendGate(daemonID string, observe bool) {
	registry.Lock()
	defer registry.Unlock()
	if observe {
		registry.observing[daemonID] = true
		// Observe Only has no admission gate. Keep the accounting separately
		// so a metered lease closing here cannot be forgotten on reactivation.
		if old := registry.gates[daemonID]; old != nil {
			account := old.memoryAccount
			registry.suspended[daemonID] = &account
		}
	} else {
		delete(registry.observing, daemonID)
		delete(registry.waitFor, daemonID)
		delete(registry.suspended, daemonID)
		delete(recreateOutcomes, daemonID)
	}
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

// A list can disprove the sample but cannot re-verify a recovery. Keep
// reservations and pending debits intact until the sampler publishes again.
func (g *hostGate) invalidateSample(daemonID string) {
	registry.Lock()
	defer registry.Unlock()
	if current := registry.gates[daemonID]; current != nil && current.changed == g.changed {
		current.pressure = "unavailable"
		close(current.changed)
		current.changed = make(chan struct{})
	}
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
	if a.trackingOnly {
		return
	}
	if a.published != nil {
		a.committed = true
		return
	}
	registry.Lock()
	defer registry.Unlock()
	a.debit(true)
}

// debt is the completed work not known to be reflected in a sample. The
// sampler may read counters while a replacement is running and publish them
// after it closes. At that point the deployment lease has already gone.
func (g *memoryAccount) debt(sample time.Time) int64 {
	if !sample.After(g.measuredAt) {
		return g.spent
	}
	if !sample.After(g.lastCommit) {
		return g.spent + g.credited
	}
	return 0
}

// memoryDebit returns the incremental charge against the admission sample
// and the remaining bytes at risk if a sample taken during Stop arrives late.
// Docker Create alone never proves that the previous container was retired.
func (a *Admission) memoryDebit(committed bool) (growth, credit int64) {
	if a.published == nil {
		if committed {
			return a.requested, 0
		}
		return 0, 0
	}
	d := a.published
	switch {
	case a.recoveryPending:
		// Until Docker confirms which ID survived, protect both. Only
		// the original may have been resident in the admission sample.
		return d.desired.memory + d.rollbackGrowth, d.rollbackMemory - d.rollbackGrowth
	case !committed:
		return d.rollbackGrowth, d.rollbackMemory - d.rollbackGrowth
	case d.containerID != "" && !a.replaced:
		// The new ID was created but retirement of the predecessor was
		// not confirmed. Keep the more expensive path during warmup.
		growth = max(d.growth, d.rollbackGrowth)
		return growth, max(d.desired.memory, d.rollbackMemory) - growth
	default:
		return d.growth, d.desired.memory - d.growth
	}
}

// Caller holds registry.Lock. Keep only two counters per host, not a log
// of all replacements since the last sample.
func (a *Admission) debit(committed bool) {
	growth, credit := a.memoryDebit(committed)
	// Account if the host was enforcing at admission or at completion.
	// Global-only traffic entirely within Observe Only stays unmetered.
	var account *memoryAccount
	if a.gate != nil || registry.gates[a.info.ID] != nil {
		account = accountFor(a.info.ID)
	}
	if account != nil && (growth > 0 || credit > 0) {
		if account.measuredAt.After(a.plan.creditedAt) {
			account.spent += credit
		} else {
			account.credited += credit
		}
		account.spent += growth
		account.lastCommit = time.Now()
		// Real creates use ReserveDeployment. Manual growth holds a
		// locked admission through the Docker response.
		if a.published != nil || a.gate == nil {
			account.protectStartup()
		}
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

// TryLockHost is for the periodic sampler. Ordinary contention is not a
// telemetry failure. Gate freshness still expires at the original deadline.
func TryLockHost(daemonID string) (func(), bool) {
	value, _ := hostLocks.LoadOrStore(daemonID, make(chan struct{}, 1))
	lock := value.(chan struct{})
	select {
	case lock <- struct{}{}:
		return sync.OnceFunc(func() { <-lock }), true
	default:
		return nil, false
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

func reserveMemory(info system.Info, p AdaptivePolicy) int64 {
	return max(info.MemTotal/100*int64(p.ReserveMemory), int64(p.MinAvailableMiB)*mib)
}

// HostBudget is the shared ceiling for the planner, builder and admissions.
func HostBudget(info system.Info, p portainer.RuntimeResourcePolicy, policy AdaptivePolicy) (cpu, memory int64) {
	effective := (&hostGate{policy: policy}).effectivePolicy(p)
	return int64(info.NCPU) * (nano / 100) * int64(effective.HostCPUPercent),
		min(info.MemTotal/100*int64(effective.HostMemoryPercent), info.MemTotal-reserveMemory(info, policy))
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
	a, err := beginOnHost(ctx, cli, info, p, reserveBuilder)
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
	registry.Lock()
	defer registry.Unlock()
	var held int64
	for d := range registry.deployments[daemonID] {
		held += d.heldMemory(sample)
	}
	// Rollback checks the last sample after suspending the admission gate.
	// Keep metered charges until that sample reflects the committed work.
	if account := accountFor(daemonID); account != nil {
		held += account.debt(sample)
	}
	return held
}
