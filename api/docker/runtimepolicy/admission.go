// Package runtimepolicy applies the same runtime limits to Docker and Compose.
// The engine stores each allocation on its container. No polling, persistent
// counters or release hooks are needed when a container is removed.
package runtimepolicy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/system"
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
	parts := strings.Split(s, ":")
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

// Admission owns the per-daemon lock until Docker has created the containers.
// All replacements must be declared before the first Apply.
type Admission struct {
	policy    portainer.RuntimeResourcePolicy
	info      system.Info
	remaining allocation
	existing  []container.Summary
	release   func()
	gate      *hostGate
	freeBytes int64
	requested int64
}

func Begin(ctx context.Context, cli Client, policy portainer.RuntimeResourcePolicy) (*Admission, error) {
	if !policy.Enabled && !HasGates() {
		return nil, nil
	}
	info, err := cli.Info(ctx)
	if err != nil {
		return nil, fmt.Errorf("runtime limits: cannot read Docker host capacity: %w", err)
	}
	if info.OSType == "windows" || (info.Swarm.LocalNodeState != "" && info.Swarm.LocalNodeState != "inactive") {
		return nil, nil
	}
	return beginOnHost(ctx, cli, info, policy, false)
}

func beginOnHost(ctx context.Context, cli Client, info system.Info, policy portainer.RuntimeResourcePolicy, build bool) (*Admission, error) {
	if info.ID == "" {
		return nil, errors.New("runtime limits require a Docker daemon ID")
	}
	if (build || !policy.Enabled) && currentGate(info.ID) == nil {
		return nil, nil
	}
	release, err := LockHost(ctx, info.ID)
	if err != nil {
		return nil, err
	}
	a, err := prepare(ctx, cli, info, policy, build)
	if err != nil || a == nil {
		release()
		return nil, err
	}
	a.release = release
	return a, nil
}

func prepare(ctx context.Context, cli Client, info system.Info, policy portainer.RuntimeResourcePolicy, build bool) (*Admission, error) {
	// Re-read after waiting for a concurrent create or controller tick.
	g := currentGate(info.ID)
	if g != nil {
		if err := g.validate(); err != nil {
			return nil, err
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
		reserve := max(info.MemTotal/100*int64(g.policy.ReserveMemory), int64(g.policy.MinAvailableMiB)*mib)
		a.remaining.memory = min(a.remaining.memory, info.MemTotal-reserve)
		a.freeBytes = min(g.availableMiB, info.MemTotal/mib)*mib - reserve - g.spent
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
	items, err := cli.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", Label))})
	if err != nil {
		return nil, fmt.Errorf("runtime limits: cannot list Docker host allocations: %w", err)
	}
	a.existing = items
	return a, nil
}

func (a *Admission) Close() {
	if a.release != nil {
		a.release()
	}
}

// ReplaceContainer releases only the exact old container for a recreation.
func (a *Admission) ReplaceContainer(id string) {
	for i, c := range a.existing {
		if c.ID == id {
			a.existing[i].Labels = nil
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
	for i, c := range a.existing {
		if service != "" && composeService(c, project) == service {
			a.existing[i].Labels = nil
		}
	}
}

// RemoveOrphans credits only the services Compose will remove before creating
// new ones. keep includes services in disabled profiles.
func (a *Admission) RemoveOrphans(project string, keep []string) {
	for i, c := range a.existing {
		if service := composeService(c, project); service != "" && !slices.Contains(keep, service) {
			a.existing[i].Labels = nil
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
	for _, item := range a.existing {
		raw, ok := item.Labels[Label]
		if !ok {
			continue
		}
		reserved, err := parseAllocation(raw)
		if err != nil {
			return err
		}
		if err := a.charge(reserved, 1); err != nil {
			return fmt.Errorf("existing containers exceed the Docker host %s budget. Remove unused containers (including stopped ones) or increase the budget in Settings", err)
		}
	}
	a.existing = nil
	return nil
}

// Apply calculates the effective limits before publishing an allocation label.
func (a *Admission) Apply(host *container.HostConfig, labels map[string]string, copies int) error {
	return a.ApplyTo(host, labels, copies, "", labels["com.docker.compose.project"], labels["com.docker.compose.service"])
}

// ApplyTo also accepts the project and service known to Compose before it
// populates the Docker labels, and the exact name for standalone creates.
func (a *Admission) ApplyTo(host *container.HostConfig, labels map[string]string, copies int, name, stack, service string) error {
	if copies < 1 || labels == nil || host == nil {
		return errors.New("missing runtime resource configuration or replica count")
	}
	if err := a.chargeExisting(); err != nil {
		return err
	}
	var rule Rule
	if a.gate != nil {
		rule = a.gate.policy.RuleFor(strings.TrimPrefix(name, "/"), stack, service)
	}
	v, err := a.limit(host, rule)
	if err != nil {
		return err
	}
	if err := a.chargeNew(v, int64(copies)); err != nil {
		return fmt.Errorf("Docker host %s budget exceeded. Lower the requested limits or replica count, remove unused containers (including stopped ones), or increase the budget in Settings", err)
	}
	a.requested += v.memory * int64(copies)
	labels[Label] = v.String()
	return nil
}
