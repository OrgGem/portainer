// Package runtimepolicy applies the same runtime limits to Docker and Compose.
// The engine stores each allocation on its container. No polling, persistent
// counters or release hooks are needed when a container is removed.
package runtimepolicy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/system"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
)

// Label is immutable over the lifetime of a container, including when stopped.
const Label = "io.portainer.runtime.allocation.v1"

const (
	mib  = 1 << 20
	nano = 1_000_000_000
)

// Eligible confines this policy to standalone Docker connections. The actual
// OS and Swarm membership are checked against the engine at admission time.
func Eligible(endpoint *portainer.Endpoint) bool {
	return endpoint != nil && endpoint.ContainerEngine != portainer.ContainerEnginePodman &&
		(endpoint.Type == portainer.DockerEnvironment || endpoint.Type == portainer.AgentOnDockerEnvironment)
}

type Client interface {
	Info(context.Context) (system.Info, error)
	ContainerList(context.Context, container.ListOptions) ([]container.Summary, error)
}

type allocation struct{ cpu, memory, disk int64 }

func (v allocation) String() string {
	return fmt.Sprintf("%d:%d:%d", v.cpu, v.memory, v.disk)
}

func parseAllocation(s string) (allocation, error) {
	parts := strings.SplitN(s, ":", 3)
	var v allocation
	if len(parts) == 3 {
		cpu, e1 := strconv.ParseInt(parts[0], 10, 64)
		mem, e2 := strconv.ParseInt(parts[1], 10, 64)
		disk, e3 := strconv.ParseInt(parts[2], 10, 64)
		if e1 == nil && e2 == nil && e3 == nil && cpu > 0 && mem > 0 && disk >= 0 {
			return allocation{cpu, mem, disk}, nil
		}
	}
	return v, errors.New("invalid container runtime allocation label")
}

var hostLocks sync.Map // Docker daemon ID, shared by all local and Agent endpoints in this server.

// Admission owns the daemon lock until Close or ReserveDeployment.
// All replacements must be declared before the first Apply.
type Admission struct {
	endpointID       portainer.EndpointID
	originalNetworks string
	policy           portainer.RuntimeResourcePolicy
	info             system.Info
	remaining        allocation
	existing         []container.Summary
	release          func()
	gate             *hostGate
	freeBytes        int64
	requested        int64
	plan             deployment
	credits          map[string][]replica
	readReplica      func(*replica)
	repair           *allocation
	liveCPU          int64 // verified finite limit at direct Recreate
	deferredCPU      int64 // recovery ceiling carried across IDs during overcommit
	charged          bool
	published        *deployment
	committed        bool
	replaced         bool
	trackingOnly     bool
	wasRunning       bool
	operation        string
	recoveryPending  bool
	restored         bool
	cleanupPending   bool
	handoffPending   bool
	stopPending      bool
	stoppingSince    string
	recorded         *Recovery
	recoveryReason   string
	uncertainID      string
	recheckMemory    func() (int64, error)
	refreshDebit     int64
}

type operation uint8

const (
	inspectCapacity operation = iota
	createContainer
	replaceWorkload
	reserveBuilder
)

// Begin checks capacity without registering an Observe Only deployment.
func Begin(ctx context.Context, cli Client, policy portainer.RuntimeResourcePolicy) (*Admission, error) {
	return begin(ctx, cli, policy, inspectCapacity)
}

// BeginCreate tracks a real Docker request even in Observe Only. Call Close
// after the round trip. Begin remains a non-tracking capacity probe.
func BeginCreate(ctx context.Context, cli Client, policy portainer.RuntimeResourcePolicy) (*Admission, error) {
	return begin(ctx, cli, policy, createContainer)
}

// BeginReplacement admits only non-expanding recovery operations when over
// budget. Callers must identify the exact replaced container or services.
func BeginReplacement(ctx context.Context, cli Client, policy portainer.RuntimeResourcePolicy) (*Admission, error) {
	return begin(ctx, cli, policy, replaceWorkload)
}

func begin(ctx context.Context, cli Client, policy portainer.RuntimeResourcePolicy, op operation) (*Admission, error) {
	if !policy.Enabled {
		active := TracksDeployments
		if op == inspectCapacity {
			active = HasGates
		}
		if !active() {
			return nil, nil
		}
	}
	info, err := cli.Info(ctx)
	if err != nil {
		return nil, fmt.Errorf("runtime limits: cannot read Docker host capacity: %w", err)
	}
	if info.OSType == "windows" || (info.Swarm.LocalNodeState != "" && info.Swarm.LocalNodeState != "inactive") {
		return nil, nil
	}
	return beginOnHost(ctx, cli, info, policy, op)
}

func beginOnHost(ctx context.Context, cli Client, info system.Info, policy portainer.RuntimeResourcePolicy, op operation) (*Admission, error) {
	if info.ID == "" {
		return nil, errors.New("runtime limits require a Docker daemon ID")
	}
	if op == reserveBuilder && currentGate(info.ID) == nil {
		return nil, nil
	}
	release, err := LockHost(ctx, info.ID)
	if err != nil {
		return nil, err
	}
	a, err := prepare(ctx, cli, info, policy, op)
	if err != nil || a == nil {
		if err == nil && (op == createContainer || op == replaceWorkload) {
			a = registerUnmetered(info)
		}
		release()
		return a, err
	}
	a.release = release
	return a, nil
}

func prepare(ctx context.Context, cli Client, info system.Info, policy portainer.RuntimeResourcePolicy, op operation) (*Admission, error) {
	build, replacement := op == reserveBuilder, op == replaceWorkload
	// Re-read after waiting for a concurrent create or controller tick.
	g, pending := admissionSnapshot(info.ID)
	if g != nil {
		if err := g.validate(); err != nil {
			return nil, err
		}
		if WaitingForDeployments(info.ID, g.sampleAt) {
			return nil, errors.New("wait for deployments started in Observe Only and a fresh RAM sample")
		}
		if g.overBudget && !replacement {
			if g.diagnostic != "" {
				return nil, fmt.Errorf("Docker host is over budget: %s", g.diagnostic)
			}
			return nil, errors.New("Docker host is over budget; only verified reductions or replacements are allowed")
		}
		if g.policy.Mode == "hybrid" && (g.pressure == "critical" || (build && g.pressure == "high")) {
			return nil, fmt.Errorf("Docker host pressure is %s; retry after recovery", g.pressure)
		}
		if g.availableMiB <= int64(g.policy.MinAvailableMiB) {
			return nil, errors.New("host memory is at or below the configured minimum available")
		}
		policy = g.effectivePolicy(policy)
	} else if build || !policy.Enabled {
		return nil, nil
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	if info.OSType != "linux" || info.NCPU < 1 || info.MemTotal < 1 ||
		!info.MemoryLimit || !info.CPUCfsQuota || !info.CPUCfsPeriod {
		return nil, errors.New("runtime limits require a Linux Docker host with a daemon ID, CPU quotas and memory limit support")
	}
	if !build && policy.DiskLimitMiB > 0 && !supportsSize(info) {
		return nil, fmt.Errorf("runtime limits: Docker driver %q does not support writable layer quotas on this host. Use overlay2 on XFS with project quotas, btrfs or zfs, or disable writable layer limits in Settings", info.Driver)
	}
	a := &Admission{
		policy: policy, info: info, gate: g,
		remaining: allocation{int64(info.NCPU) * (nano / 100) * int64(policy.HostCPUPercent), info.MemTotal / 100 * int64(policy.HostMemoryPercent), int64(policy.HostDiskMiB) * mib},
	}
	if g != nil {
		reserve := reserveMemory(info, g.policy)
		a.remaining.cpu, a.remaining.memory = HostBudget(info, policy, g.policy)
		a.freeBytes = min(g.usableMiB(), info.MemTotal/mib)*mib - reserve - g.spent
		if err := a.charge(g.adopted, 1); err != nil {
			return nil, fmt.Errorf("adopted containers exceed host %s budget", err)
		}
		if !build {
			if cpu, memory := ActiveBuildBudget(info.ID); cpu > 0 {
				if err := a.chargeNew(allocation{cpu: cpu, memory: memory}, 1); err != nil {
					return nil, fmt.Errorf("managed builder uses remaining host budget: %w", err)
				}
			}
		}
	}
	options := container.ListOptions{All: true}
	if g == nil || len(g.byContainer) == 0 {
		options.Filters = filters.NewArgs(filters.Arg("label", Label))
	}
	items, err := cli.ContainerList(ctx, options)
	if err != nil {
		return nil, fmt.Errorf("runtime limits: cannot list Docker host allocations: %w", err)
	}
	if g != nil && !g.holdsMatch(items) {
		g.invalidateSample(info.ID)
		return nil, errors.New("Recreate recovery changed. Host capacity unavailable until the next verified sample")
	}
	for _, d := range pending {
		if err := a.charge(d.pending(items), 1); err != nil {
			return nil, fmt.Errorf("in-progress deployments use the host %s budget", err)
		}
		if g != nil {
			a.freeBytes -= d.heldMemory(g.sampleAt)
		}
	}
	if g != nil && replacement {
		a.readReplica = replacementReader(ctx, cli, g.sampleAt, info.MemTotal, g.pageSize)
		if g.ReadMemory != nil {
			deadline := time.Now().Add(3 * time.Second)
			a.recheckMemory = func() (int64, error) {
				child, cancel := context.WithDeadline(ctx, deadline)
				defer cancel()
				n, err := g.ReadMemory(child)
				if err != nil || child.Err() != nil || n < 0 || n > info.MemTotal {
					return 0, errors.New("cannot confirm free host memory for the replacement. Check the host metrics mount and Companion Agent")
				}
				return n, nil
			}
		}
	}
	a.existing = items
	return a, nil
}

func (a *Admission) Close() {
	if a.published != nil {
		a.closeJournal()
		registry.Lock()
		a.debit(a.committed)
		a.finishRecreate()
		delete(registry.deployments[a.info.ID], a.published)
		if len(registry.deployments[a.info.ID]) == 0 {
			delete(registry.deployments, a.info.ID)
		}
		a.published = nil
		registry.Unlock()
	}
	if a.release != nil {
		a.release()
	}
}

// DaemonID identifies the daemon whose budget this admission owns.
func (a *Admission) DaemonID() string { return a.info.ID }

// ReplaceContainer releases only the exact old container for a recreation.
// Snapshot the original Docker inspection before the caller adjusts its
// copy. A malformed label must not be used to infer a previous ceiling.
func (a *Admission) ReplaceContainer(id string, inspected ...*container.HostConfig) {
	a.operation = uuid.NewString()
	a.plan.containerID = id
	a.liveCPU, a.deferredCPU = 0, 0
	a.reservePredecessor(id, inspected...)
	a.repair = nil
	if len(inspected) != 1 || inspected[0] == nil || id == "" {
		return
	}
	for _, item := range a.existing {
		if item.ID == id && item.State == "running" {
			a.liveCPU = a.inspectedCPU(inspected[0])
			if _, err := readAllocation(item, a.info); err != nil {
				a.repair = a.inspectedLimits(inspected[0])
			}
			return
		}
	}
}

// Compose only reconciles containers with a config hash in the selected
// project. One-off runs keep their allocations independently.
func composeService(c container.Summary, project string) string {
	_, hasHash := c.Labels["com.docker.compose.config-hash"]
	if !hasHash || project == "" || c.Labels["com.docker.compose.project"] != project || strings.EqualFold(c.Labels["com.docker.compose.oneoff"], "true") {
		return ""
	}
	return c.Labels["com.docker.compose.service"]
}

func (a *Admission) ReplaceService(project, service string) {
	if a.plan.services == nil {
		a.plan.services = map[string]bool{}
	}
	if service != "" && project != "" {
		a.plan.project = project
		a.plan.services[service] = true
	}
}

// RemoveOrphans credits only the services Compose will remove before creating
// new ones. keep includes services in disabled profiles.
func (a *Admission) RemoveOrphans(project string, keep []string) {
	for _, c := range a.existing {
		if service := composeService(c, project); service != "" && !slices.Contains(keep, service) {
			a.ReplaceService(project, service)
		}
	}
}

func (a *Admission) charge(v allocation, copies int64) error {
	// Check with division before multiplying by a user-supplied replica count.
	switch {
	case v.cpu > a.remaining.cpu/copies:
		return errors.New("CPU")
	case v.memory > a.remaining.memory/copies:
		return errors.New("memory")
	case a.policy.HostDiskMiB > 0 && v.disk > a.remaining.disk/copies:
		return errors.New("writable layer")
	}
	a.remaining.cpu -= v.cpu * copies
	a.remaining.memory -= v.memory * copies
	if a.policy.HostDiskMiB > 0 {
		a.remaining.disk -= v.disk * copies
	}
	return nil
}

// freeBytes and the total quota are independent constraints. The former
// includes host processes and workloads outside Portainer's control.
func (a *Admission) chargeNew(v allocation, copies int64) error {
	if a.gate != nil && v.memory > a.freeBytes/copies {
		return errors.New("memory (minimum available)")
	}
	if err := a.charge(v, copies); err != nil {
		return err
	}
	if a.gate != nil {
		a.freeBytes -= v.memory * copies
	}
	return nil
}

func (a *Admission) chargeExisting() error {
	if a.charged {
		return nil
	}
	adopted := map[string]Adopted{}
	if a.gate != nil {
		adopted = maps.Clone(a.gate.byContainer)
	}
	a.credits = map[string][]replica{}
	for _, item := range a.existing {
		_, managed := item.Labels[Label]
		value, selected := adopted[item.ID]
		if !managed && !selected {
			continue
		}
		delete(adopted, item.ID)
		v, err := readAllocation(item, a.info)
		if !managed {
			v = allocation{cpu: value.CPU, memory: value.Memory}
		}
		if a.plan.includes(item) {
			if a.gate != nil && a.gate.holds(item.ID) {
				return errors.New("Recreate recovery pending for this workload. Finish cleanup before replacing it")
			}
			// An unreadable label is not proof of an unlimited adopted
			// replica. Only direct Recreate has an inspected repair bound.
			if err != nil && a.gate != nil && a.repair == nil {
				return fmt.Errorf("%w. Use Recreate with verified limits to repair this workload before deploying it", err)
			}
			// Direct recreate and Compose both stop the old replica before
			// starting its replacement. No available-RAM credit for stopped
			// containers or unusable metadata.
			if item.ID != "" {
				key := composeService(item, a.plan.project)
				a.credits[key] = append(a.credits[key], replica{allocation: v, id: item.ID, running: item.State == "running"})
			}
			continue
		}
		if err != nil {
			// An invalid allocation on another workload cannot be
			// counted as zero. The only individual exception is a
			// non-expanding repair under a measured, closed gate.
			if a.repair != nil && a.gate != nil && a.gate.overBudget {
				continue
			}
			if a.gate != nil {
				return fmt.Errorf("%w. Use Recreate to repair one running container at a time with verified CPU and memory limits", err)
			}
			return fmt.Errorf("%w. Replace affected replicas together", err)
		}
		if err := a.chargeExistingAllocation(v); err != nil {
			return err
		}
	}
	// A disappeared adopted ID must not silently release its reservation.
	// The next confirmed measurement will reconcile it.
	for _, v := range adopted {
		if err := a.chargeExistingAllocation(allocation{cpu: v.CPU, memory: v.Memory}); err != nil {
			return err
		}
	}
	a.existing = nil
	a.charged = true
	return nil
}

func (a *Admission) chargeExistingAllocation(v allocation) error {
	if a.gate != nil && a.gate.overBudget {
		// Recovery can proceed incrementally even when unrelated services
		// still exceed the budget. Each service must prove non-expansion.
		return nil
	}
	if err := a.charge(v, 1); err != nil {
		if a.gate == nil {
			return fmt.Errorf("Docker host %s budget exceeded by existing reservations. The global limits in Settings still apply. Reduce enough replicas or services together to fit the total budget, including stopped containers", err)
		}
		return fmt.Errorf("Docker host %s budget exceeded by existing reservations. Wait for pending deployments, remove unused containers (including stopped ones) or review the budget in Settings", err)
	}
	return nil
}

// Apply calculates the effective limits before publishing an allocation label.
func (a *Admission) Apply(host *container.HostConfig, labels map[string]string, copies int) error {
	return a.ApplyTo(host, labels, copies, "", labels["com.docker.compose.project"], labels["com.docker.compose.service"])
}

// ApplyTo also accepts the project and service known to Compose before it
// populates the Docker labels, and the exact name for standalone creates.
func (a *Admission) ApplyTo(host *container.HostConfig, labels map[string]string, copies int, name, stack, service string) error {
	if err := CheckQuarantine(a.info.ID, Quarantine{ID: a.plan.containerID, Name: name, Stack: stack, Service: service}); err != nil {
		return err
	}
	if a.trackingOnly {
		return nil
	}
	if copies < 1 || labels == nil || host == nil {
		return errors.New("missing runtime resource configuration or replica count")
	}
	if a.gate != nil && a.gate.holds(a.plan.containerID) {
		return errors.New("Recreate recovery pending for this workload. Finish cleanup before replacing it")
	}
	if err := a.chargeExisting(); err != nil {
		return err
	}
	var rule Rule
	if a.gate != nil {
		rule = a.gate.policy.RuleFor(strings.TrimPrefix(name, "/"), stack, service)
	}
	if source := a.plan.predecessor; source != nil {
		// Only an unlabelled adoption needs an extra rollback reservation.
		// Existing immutable labels are counted even for stopped containers.
		_, managed := labels[Label]
		_, observed := a.gate.byContainer[a.plan.containerID]
		if managed || (!observed && !rule.Adopt) {
			a.plan.predecessor = nil
		}
	}
	v, err := a.limit(host, rule)
	if err != nil {
		return err
	}
	if a.deferredCPU > 0 {
		// Preserve the verified reservation on the label while starting at
		// the current or a lower quota. Never spend a temporary CPU cut.
		if copies != 1 || v.cpu > a.liveCPU || a.plan.containerID == "" {
			return errors.New("cannot increase the running quota during overcommitted recreation")
		}
		capCPU, _ := containerCeilings(a.info, a.policy, rule)
		target := min(capCPU, a.deferredCPU)
		if host.CPUQuota > 0 {
			target = nanoForQuota(quotaForCPU(target, host.CPUPeriod), host.CPUPeriod)
		}
		v.cpu = max(v.cpu, target)
	}
	if a.repair != nil && (copies != 1 || v.cpu > a.repair.cpu || v.memory > a.repair.memory || v.disk > a.repair.disk) {
		return errors.New("repair must not increase the inspected CPU, memory or writable layer ceiling")
	}
	if a.plan.containerID != "" {
		a.plan.name = strings.TrimPrefix(name, "/")
		a.plan.project = stack
	}
	if err := a.chargeReplacement(v, &host.Resources, int64(copies), service); err != nil {
		if errors.Is(err, errReplacement) {
			return err
		}
		return fmt.Errorf("Docker host %s budget exceeded. Lower the requested limits or replica count, remove unused containers (including stopped ones), or increase the budget in Settings", err)
	}
	a.plan.desired.cpu += v.cpu * int64(copies)
	a.plan.desired.memory += v.memory * int64(copies)
	if a.policy.HostDiskMiB > 0 {
		a.plan.desired.disk += v.disk * int64(copies)
	}
	labels[Label] = v.String()
	return nil
}
