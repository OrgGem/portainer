package runtimepolicy

import (
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/go-units"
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

func (a *Admission) limit(h *container.HostConfig, rule Rule) (allocation, error) {
	p := a.policy
	// A workload override can only tighten a host or global ceiling.
	if rule.MaxCPUPercent > 0 {
		p.CPUPercent = min(p.CPUPercent, rule.MaxCPUPercent)
	}
	if rule.MaxMemoryPercent > 0 {
		p.MemoryPercent = min(p.MemoryPercent, rule.MaxMemoryPercent)
	}
	v := allocation{cpu: int64(a.info.NCPU) * (nano / 100) * int64(p.CPUPercent), memory: a.info.MemTotal / 100 * int64(p.MemoryPercent)}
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
		quota := v.cpu * period / nano
		if h.CPUQuota > 0 {
			quota = min(quota, h.CPUQuota)
		}
		if quota < 1000 {
			return allocation{}, errors.New("CPU limit is too small for the requested CPU period")
		}
		h.CPUQuota = quota
		v.cpu = (quota*nano + period - 1) / period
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
	if update.Memory < 0 || update.Memory > reserved.memory || update.NanoCPUs < 0 || update.NanoCPUs > reserved.cpu {
		return fmt.Errorf("runtime allocation exceeded (%.3f CPUs, %d MiB RAM). Recreate the container to request a new allocation", float64(reserved.cpu)/nano, reserved.memory/mib)
	}
	if update.CPUPeriod != 0 || update.CPUQuota != 0 {
		period := update.CPUPeriod
		if period == 0 {
			period = current.HostConfig.CPUPeriod
		}
		if period == 0 {
			period = 100000
		}
		quota := update.CPUQuota
		if quota == 0 {
			quota = current.HostConfig.CPUQuota
		}
		if period < 1000 || period > 1000000 || quota < 1000 || quota > reserved.cpu*period/nano {
			return errors.New("CPU quota exceeds the runtime allocation. Recreate the container to request a new allocation")
		}
	}
	if current.HostConfig.MemorySwap > 0 && current.HostConfig.Memory == current.HostConfig.MemorySwap && (update.MemorySwap != 0 || update.Memory != 0) {
		update.MemorySwap = current.HostConfig.Memory
		if update.Memory > 0 {
			update.MemorySwap = update.Memory
		}
	}
	return nil
}
