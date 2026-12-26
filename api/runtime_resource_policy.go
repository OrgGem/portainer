package portainer

import "errors"

// RuntimeResourcePolicy limits application containers created through Portainer.
// CPU and memory percentages use the total capacity of each Docker host.
type RuntimeResourcePolicy struct {
	Enabled bool `json:"Enabled"`
	// Per-container CPU ceiling as a percentage of the host.
	CPUPercent int `json:"CPUPercent" minimum:"1" maximum:"100" example:"20"`
	// Per-container RAM ceiling as a percentage of the host.
	MemoryPercent int `json:"MemoryPercent" minimum:"1" maximum:"100" example:"10"`
	// Shared CPU budget across managed containers on one Docker host.
	HostCPUPercent int `json:"HostCPUPercent" minimum:"1" maximum:"100" example:"80"`
	// Shared RAM budget across managed containers on one Docker host.
	HostMemoryPercent int `json:"HostMemoryPercent" minimum:"1" maximum:"100" example:"80"`
	// Writable layer quota in MiB per container. Use 0 to disable or at least 64 to enable.
	DiskLimitMiB int `json:"DiskLimitMiB" minimum:"0" maximum:"1048576"`
	// Shared writable layer budget in MiB. A nonzero budget requires a per-container quota.
	HostDiskMiB int `json:"HostDiskMiB" minimum:"0" maximum:"16777216"`
	// Maximum size of each local or json-file log file in MiB. Use 0 to leave rotation unchanged.
	LogSizeMiB int `json:"LogSizeMiB" minimum:"0" maximum:"1024"`
}

func DefaultRuntimeResourcePolicy() RuntimeResourcePolicy {
	return RuntimeResourcePolicy{
		CPUPercent:        20,
		MemoryPercent:     10,
		HostCPUPercent:    80,
		HostMemoryPercent: 80,
	}
}

func (p RuntimeResourcePolicy) Normalized() RuntimeResourcePolicy {
	// A disable-only update and legacy databases have no configured limits.
	if p == (RuntimeResourcePolicy{}) {
		return DefaultRuntimeResourcePolicy()
	}
	return p
}

func (s *Settings) EffectiveRuntimeResourcePolicy() RuntimeResourcePolicy {
	if s.RuntimeResourcePolicy == nil {
		return DefaultRuntimeResourcePolicy()
	}
	return s.RuntimeResourcePolicy.Normalized()
}

func (p RuntimeResourcePolicy) Validate() error {
	p = p.Normalized()
	switch {
	case p.HostCPUPercent < 1 || p.HostCPUPercent > 100:
		return errors.New("host CPU budget must be between 1 and 100 percent")
	case p.HostMemoryPercent < 1 || p.HostMemoryPercent > 100:
		return errors.New("host memory budget must be between 1 and 100 percent")
	case p.CPUPercent < 1 || p.CPUPercent > p.HostCPUPercent:
		return errors.New("container CPU limit must be at least 1 percent and within the host CPU budget")
	case p.MemoryPercent < 1 || p.MemoryPercent > p.HostMemoryPercent:
		return errors.New("container memory limit must be at least 1 percent and within the host memory budget")
	case p.DiskLimitMiB != 0 && (p.DiskLimitMiB < 64 || p.DiskLimitMiB > 1048576):
		return errors.New("container disk limit must be 0 or between 64 and 1048576 MiB")
	case p.HostDiskMiB < 0 || p.HostDiskMiB > 16777216:
		return errors.New("host disk budget must be between 0 and 16777216 MiB")
	case p.HostDiskMiB != 0 && (p.DiskLimitMiB == 0 || p.HostDiskMiB < p.DiskLimitMiB):
		return errors.New("a host disk budget requires a positive container disk limit within that budget")
	case p.LogSizeMiB < 0 || p.LogSizeMiB > 1024:
		return errors.New("log file size must be between 0 and 1024 MiB")
	}
	return nil
}
