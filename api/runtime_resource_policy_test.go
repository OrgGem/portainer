package portainer

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRuntimeResourcePolicyDefaults(t *testing.T) {
	t.Parallel()
	legacy := &Settings{}
	defaults := RuntimeResourcePolicy{CPUPercent: 20, MemoryPercent: 10, HostCPUPercent: 80, HostMemoryPercent: 80}
	require.Equal(t, defaults, legacy.EffectiveRuntimeResourcePolicy())
	require.Nil(t, legacy.RuntimeResourcePolicy)
	require.Equal(t, defaults, RuntimeResourcePolicy{}.Normalized())
	require.NoError(t, RuntimeResourcePolicy{}.Validate())
	require.Error(t, RuntimeResourcePolicy{Enabled: true}.Validate())
}

func TestRuntimeResourcePolicyValidation(t *testing.T) {
	t.Parallel()
	for _, valid := range []RuntimeResourcePolicy{
		{Enabled: true, CPUPercent: 1, MemoryPercent: 1, HostCPUPercent: 1, HostMemoryPercent: 1},
		{Enabled: true, CPUPercent: 100, MemoryPercent: 100, HostCPUPercent: 100, HostMemoryPercent: 100, DiskLimitMiB: 1048576, HostDiskMiB: 16777216, LogSizeMiB: 1024},
		{Enabled: true, CPUPercent: 20, MemoryPercent: 10, HostCPUPercent: 80, HostMemoryPercent: 80, DiskLimitMiB: 64, HostDiskMiB: 64, LogSizeMiB: 1},
		{CPUPercent: 25, MemoryPercent: 25, HostCPUPercent: 75, HostMemoryPercent: 75, DiskLimitMiB: 64},
	} {
		require.NoError(t, valid.Validate())
		require.Equal(t, valid, valid.Normalized())
	}
	for name, mutate := range map[string]func(*RuntimeResourcePolicy){
		"missing cpu":              func(p *RuntimeResourcePolicy) { p.CPUPercent = 0 },
		"missing memory":           func(p *RuntimeResourcePolicy) { p.MemoryPercent = 0 },
		"cpu over budget":          func(p *RuntimeResourcePolicy) { p.CPUPercent = 81 },
		"memory over budget":       func(p *RuntimeResourcePolicy) { p.MemoryPercent = 81 },
		"host cpu out of range":    func(p *RuntimeResourcePolicy) { p.HostCPUPercent = 101 },
		"host memory out of range": func(p *RuntimeResourcePolicy) { p.HostMemoryPercent = 101 },
		"disk too small":           func(p *RuntimeResourcePolicy) { p.DiskLimitMiB = 63 },
		"disk too large":           func(p *RuntimeResourcePolicy) { p.DiskLimitMiB = 1048577 },
		"missing disk quota":       func(p *RuntimeResourcePolicy) { p.HostDiskMiB = 512 },
		"disk over budget":         func(p *RuntimeResourcePolicy) { p.DiskLimitMiB, p.HostDiskMiB = 512, 511 },
		"host disk too large":      func(p *RuntimeResourcePolicy) { p.DiskLimitMiB, p.HostDiskMiB = 512, 16777217 },
		"negative log size":        func(p *RuntimeResourcePolicy) { p.LogSizeMiB = -1 },
		"log size too large":       func(p *RuntimeResourcePolicy) { p.LogSizeMiB = 1025 },
	} {
		t.Run(name, func(t *testing.T) {
			policy := DefaultRuntimeResourcePolicy()
			policy.Enabled = true
			mutate(&policy)
			require.Error(t, policy.Validate())
		})
	}
}
