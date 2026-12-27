package runtimepolicy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/go-units"
	portainer "github.com/portainer/portainer/api"
)

// Docker verifies mount options (including pquota) when it creates the layer.
// Refuse drivers known to ignore storage options before trying to deploy.
func supportsSize(info system.Info) bool {
	switch info.Driver {
	case "btrfs", "zfs":
		return true
	case "overlay2":
		for _, kv := range info.DriverStatus {
			if strings.EqualFold(kv[0], "Backing Filesystem") && strings.EqualFold(kv[1], "xfs") {
				return true
			}
		}
	}
	return false
}

func containerCeilings(info system.Info, p portainer.RuntimeResourcePolicy, rule Rule) (int64, int64) {
	// A workload override can only tighten a host or global ceiling.
	if rule.MaxCPUPercent > 0 {
		p.CPUPercent = min(p.CPUPercent, rule.MaxCPUPercent)
	}
	if rule.MaxMemoryPercent > 0 {
		p.MemoryPercent = min(p.MemoryPercent, rule.MaxMemoryPercent)
	}
	return int64(info.NCPU) * (nano / 100) * int64(p.CPUPercent), info.MemTotal / 100 * int64(p.MemoryPercent)
}

func (a *Admission) limit(h *container.HostConfig, rule Rule) (allocation, error) {
	p := a.policy
	var v allocation
	v.cpu, v.memory = containerCeilings(a.info, p, rule)
	if h.NanoCPUs < 0 || h.CPUPeriod < 0 || h.CPUQuota < -1 || h.Memory < 0 || h.MemoryReservation < 0 || h.MemorySwap < -1 {
		return allocation{}, errors.New("invalid negative Docker resource limit")
	}
	if h.CPUQuota > 0 || h.CPUPeriod > 0 {
		if h.NanoCPUs != 0 {
			return allocation{}, errors.New("cannot combine cpus with cpu_quota or cpu_period")
		}
		period := h.CPUPeriod
		if period == 0 {
			period = 100000
		}
		if period < 1000 || period > 1000000 {
			return allocation{}, errors.New("CPU period must be between 1000 and 1000000 microseconds")
		}
		quota := quotaForCPU(v.cpu, period)
		if h.CPUQuota > 0 {
			quota = min(quota, h.CPUQuota)
		}
		if quota < 1000 {
			return allocation{}, errors.New("CPU limit is too small for the requested CPU period")
		}
		h.CPUPeriod = period
		h.CPUQuota = quota
		v.cpu = nanoForQuota(quota, period)
	} else {
		if h.NanoCPUs > 0 {
			v.cpu = min(v.cpu, h.NanoCPUs)
		}
		if v.cpu < nano/100 {
			return allocation{}, errors.New("CPU limit is below Docker's minimum of 0.01 CPUs")
		}
		h.NanoCPUs = v.cpu
		h.CPUQuota = 0
	}
	if h.Memory > 0 {
		v.memory = min(v.memory, h.Memory)
	}
	if v.memory < 6*mib {
		return allocation{}, errors.New("runtime memory limit is below Docker's 6 MiB minimum")
	}
	if h.MemoryReservation > v.memory {
		return allocation{}, errors.New("memory reservation exceeds the runtime memory limit. Reduce the reservation or raise the limit in Settings")
	}
	h.Memory = v.memory
	if a.info.SwapLimit {
		h.MemorySwap = h.Memory
	}
	if p.DiskLimitMiB > 0 {
		v.disk = int64(p.DiskLimitMiB) * mib
		if h.StorageOpt == nil {
			h.StorageOpt = make(map[string]string)
		} else {
			h.StorageOpt = maps.Clone(h.StorageOpt)
		}
		for key, raw := range h.StorageOpt {
			if !strings.EqualFold(key, "size") {
				continue
			}
			size, err := units.RAMInBytes(raw)
			if err != nil || size < 0 {
				return allocation{}, errors.New("invalid writable layer size in storage options")
			}
			if size > 0 {
				v.disk = min(v.disk, size)
			}
			delete(h.StorageOpt, key)
		}
		h.StorageOpt["size"] = strconv.FormatInt(v.disk, 10)
	}
	if p.LogSizeMiB > 0 {
		if err := limitLogs(&h.LogConfig, a.info.LoggingDriver, int64(p.LogSizeMiB)*mib); err != nil {
			return allocation{}, err
		}
	}
	return v, nil
}

func limitLogs(cfg *container.LogConfig, fallback string, size int64) error {
	driver := cfg.Type
	if driver == "" {
		driver = fallback
	}
	if driver != "local" && driver != "json-file" {
		return nil
	}
	options := maps.Clone(cfg.Config)
	if options == nil {
		options = make(map[string]string)
	}
	if current, ok := options["max-size"]; ok && current != "-1" {
		n, err := units.FromHumanSize(current)
		if err != nil || n <= 0 {
			return errors.New("invalid Docker log max-size")
		}
		size = min(size, n)
	}
	files := 3
	if raw, ok := options["max-file"]; ok {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return errors.New("invalid Docker log max-file")
		}
		files = min(files, n)
	}
	options["max-size"] = strconv.FormatInt(size, 10)
	options["max-file"] = strconv.Itoa(files)
	cfg.Type, cfg.Config = driver, options
	return nil
}

// Match the actual CFS configuration, rounding down for a quota and up
// when recording the allocation. Avoid multiplying a full CPU count by a
// high-resolution period on high-core-count hosts.
func quotaForCPU(cpu, period int64) int64 {
	return cpu/nano*period + cpu%nano*period/nano
}

func nanoForQuota(quota, period int64) int64 {
	return quota/period*nano + (quota%period*nano+period-1)/period
}

// A disabled policy no longer creates allocations, but a managed container
// retains its immutable reservation until recreation, even after a restart.
var managedHosts sync.Map

func RememberManagedHost(daemonID string) {
	if daemonID != "" {
		managedHosts.Store(daemonID, struct{}{})
	}
}

func HasManagedHistory() bool {
	found := false
	managedHosts.Range(func(_, _ any) bool { found = true; return false })
	return found
}

func HasHostLimits(daemonID string) bool {
	_, seen := managedHosts.Load(daemonID)
	return seen || currentGate(daemonID) != nil
}

// BeginUpdate serializes the inspect and update with live adjustments.
func BeginUpdate(ctx context.Context, daemonID string) (*Admission, error) {
	release, err := LockHost(ctx, daemonID)
	if err != nil {
		return nil, err
	}
	info := system.Info{ID: daemonID}
	// An update started while observing may complete after activation.
	// Register the operation without locking out unrelated work in Observe Only.
	if tracking := registerUnmetered(info); tracking != nil {
		release()
		return tracking, nil
	}
	return &Admission{release: release, info: info}, nil
}

// CheckUpdate protects the reservation stored on a managed container. Docker
// treats zero as "unchanged" on update. Changing the original allocation
// requires recreation so its immutable label and the host accounting agree.
func CheckUpdate(current container.InspectResponse, update *container.Resources) error {
	if current.Config == nil || current.ContainerJSONBase == nil || current.HostConfig == nil {
		return errors.New("Docker did not return the current container limits")
	}
	raw, managed := current.Config.Labels[Label]
	if !managed {
		return nil
	}
	reserved, err := parseAllocation(raw)
	if err != nil {
		return err
	}
	return checkUpdateLimits(current.HostConfig, update, reserved)
}

func checkUpdateLimits(host *container.HostConfig, update *container.Resources, reserved allocation) error {
	if update.Memory < 0 || update.Memory > reserved.memory ||
		update.NanoCPUs < 0 || update.NanoCPUs > reserved.cpu ||
		update.MemoryReservation < 0 || update.MemoryReservation > reserved.memory {
		return fmt.Errorf("runtime allocation exceeded (%.3f CPUs, %d MiB RAM). Recreate the container to request a new allocation", float64(reserved.cpu)/nano, reserved.memory/mib)
	}
	if update.CPUPeriod != 0 || update.CPUQuota != 0 {
		if update.NanoCPUs != 0 {
			return errors.New("cannot combine cpus with cpu_quota or cpu_period")
		}
		period := update.CPUPeriod
		if period == 0 {
			period = host.CPUPeriod
		}
		if period == 0 {
			period = 100000
		}
		quota := update.CPUQuota
		if quota == 0 {
			quota = host.CPUQuota
		}
		if period < 1000 || period > 1000000 || quota < 1000 || quota > quotaForCPU(reserved.cpu, period) {
			return errors.New("CPU quota exceeds the runtime allocation. Recreate the container to request a new allocation")
		}
		update.CPUQuota, update.CPUPeriod = quota, period
	}
	if host.MemorySwap > 0 && host.Memory == host.MemorySwap && (update.MemorySwap != 0 || update.Memory != 0) {
		update.MemorySwap = host.Memory
		if update.Memory > 0 {
			update.MemorySwap = update.Memory
		}
	} else if update.MemorySwap != 0 && host.MemorySwap >= 0 && (update.MemorySwap < 0 || update.MemorySwap > host.MemorySwap) {
		return errors.New("swap exceeds the current allocation")
	}
	return nil
}

// CheckHostUpdate returns whether this request updates a managed or adopted
// workload. Call CheckManualUpdate on the admission before a Docker write.
// Existing containers above their desired ceiling can still move down in
// steps. Do not force an abrupt drop on an unrelated settings change.
func CheckHostUpdate(daemonID string, current container.InspectResponse, update *container.Resources) (bool, error) {
	return checkHostUpdate(daemonID, current, update, nil)
}

func checkHostUpdate(daemonID string, current container.InspectResponse, update *container.Resources, hold *Admission) (bool, error) {
	if current.Config == nil || current.ContainerJSONBase == nil || current.HostConfig == nil {
		return false, errors.New("Docker did not return the current container limits")
	}
	if err := CheckQuarantine(daemonID, Quarantine{ID: current.ID, Name: current.Name}); err != nil {
		return true, err
	}
	g := currentGate(daemonID)
	if hold.TrackingOnly() {
		// Activation waits for this write. Only the retained label applied at entry.
		g = nil
	}
	if g != nil && g.holds(current.ID) {
		return true, errors.New("Recreate recovery pending for this workload. Finish cleanup before updating limits")
	}
	if _, managed := current.Config.Labels[Label]; managed {
		if err := CheckUpdate(current, update); err != nil || g == nil {
			return true, err
		}
		return true, g.checkManualGrowth(daemonID, current, update, hold)
	}
	if g == nil {
		return false, nil
	}
	budget, adopted := g.byContainer[current.ID]
	labels := current.Config.Labels
	if !adopted && !g.policy.RuleFor(current.Name, labels["com.docker.compose.project"], labels["com.docker.compose.service"]).Adopt {
		return false, nil
	}
	host := current.HostConfig
	cpu, err := CPUCeiling(host.NanoCPUs, host.CPUQuota, host.CPUPeriod)
	if err != nil {
		return true, err
	}
	limit := allocation{cpu: cpu, memory: host.Memory}
	if limit.cpu <= 0 && adopted {
		// The first finite cap reduces an unbounded workload. Its charged
		// CPU is zero until the next measurement, not a zero-CPU ceiling.
		limit.cpu = budget.MaxCPU
		if budget.CPU > 0 {
			limit.cpu = min(limit.cpu, budget.CPU)
		}
	}
	if limit.cpu == 0 && (update.NanoCPUs != 0 || update.CPUQuota != 0 || update.CPUPeriod != 0) {
		return true, errors.New("set an explicit maximum CPU in the adoption rule and wait for a fresh sample before applying the first CPU limit")
	}
	if limit.memory == 0 && (update.Memory != 0 || update.MemorySwap != 0 || update.MemoryReservation != 0) {
		return true, errors.New("recreate this adopted container with a finite RAM allocation before changing memory limits")
	}
	if err := checkUpdateLimits(host, update, limit); err != nil {
		return true, err
	}
	// A change in CFS period can increase an adopted quota by less than
	// a nanocore and still pass the rounded ceiling check.
	increased, err := increasingCPU(host, update)
	if increased {
		return true, errors.New("CPU quota exceeds the current adopted allocation")
	}
	return true, err
}

// RestoreCPUForReplacement sets the input to ApplyTo, which still enforces
// current policy, service rules and the aggregate budget. An exact existing
// reservation is a hard upper bound, never permission to raise a manual cap.
func (a *Admission) RestoreCPUForReplacement(h *container.HostConfig, labels map[string]string, baseline int64) error {
	if a == nil || a.gate == nil || a.gate.pressure != "normal" {
		return errors.New("cannot restore a temporary CPU reduction until the host is healthy and within budget")
	}
	if _, managed := labels[Label]; managed {
		allocated, _, valid := Allocation(labels)
		if !valid {
			return errors.New("cannot restore CPU with an invalid allocation label")
		}
		baseline = min(baseline, allocated)
	} else {
		held, adopted := a.gate.byContainer[a.plan.containerID]
		if !adopted || held.CPU <= 0 || held.MaxCPU <= 0 {
			return errors.New("wait for the adopted CPU reservation to be confirmed before recreating")
		}
		baseline = min(baseline, held.CPU, held.MaxCPU)
	}
	if baseline <= 0 || baseline > int64(a.info.NCPU)*nano {
		return errors.New("invalid CPU baseline for recreation")
	}
	if a.gate.overBudget {
		// A verified, running predecessor can be replaced at its existing
		// throttle. Only its reservation is transferred, never a live increase.
		if a.liveCPU <= 0 || a.inspectedCPU(h) != a.liveCPU || a.gate.diagnostic != "" || a.repair != nil {
			return errors.New("CPU recovery requires a verified running container with finite limits and valid allocations")
		}
		for _, v := range a.gate.byContainer {
			if v.CPU <= 0 || v.Memory <= 0 {
				return errors.New("set finite limits on adopted containers before recreating a throttled workload")
			}
		}
		a.deferredCPU = baseline
		return nil
	}
	if h.NanoCPUs > 0 {
		h.NanoCPUs = baseline
		return nil
	}
	period := h.CPUPeriod
	if period == 0 {
		period = 100000
	}
	if period < 1000 || period > 1000000 || h.CPUQuota <= 0 || quotaForCPU(baseline, period) < 1000 {
		return errors.New("unsupported Docker CPU configuration for recreation")
	}
	h.CPUQuota = quotaForCPU(baseline, period)
	return nil
}

// DeferredCPU returns the label ceiling only when a direct replacement
// starts below its recovery target. A tighter operator rule takes precedence.
func (a *Admission) DeferredCPU() int64 {
	if a.deferredCPU > 0 && a.plan.desired.cpu > a.liveCPU {
		return a.plan.desired.cpu
	}
	return 0
}
