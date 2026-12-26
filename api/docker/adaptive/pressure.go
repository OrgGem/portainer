package adaptive

import (
	"time"

	"github.com/docker/docker/api/types/system"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

func unsupported(info system.Info) string {
	if info.OSType != "linux" || info.ID == "" || info.NCPU < 1 || info.MemTotal < minMemory || (info.Swarm.LocalNodeState != "" && info.Swarm.LocalNodeState != "inactive") {
		return "A standalone Linux Docker host is required."
	}
	if !info.CPUCfsQuota || !info.CPUCfsPeriod || !info.MemoryLimit {
		return "Docker cannot enforce CPU and memory ceilings on this host. Only observation is available."
	}
	return ""
}

func pressure(p runtimepolicy.AdaptivePolicy, u resourcemetrics.Usage, previous *uint64, info system.Info, now time.Time) Sample {
	bad := Sample{Pressure: "unavailable"}
	if u.SampledAt.IsZero() || now.Sub(u.SampledAt) > 45*time.Second || u.SampledAt.Sub(now) > 5*time.Second {
		return bad
	}
	for _, m := range []resourcemetrics.Metric{u.CPU, u.Memory} {
		if m.Total == nil || m.Used == nil || !(*m.Total > 0 && *m.Used >= 0 && *m.Used <= *m.Total) {
			return bad
		}
	}
	if *u.CPU.Total != float64(info.NCPU) || *u.Memory.Total > float64(info.MemTotal)*1.05 || *u.Memory.Total < float64(info.MemTotal)*0.95 {
		return bad
	}
	s := Sample{At: u.SampledAt, pageSize: u.PageSize, CPU: *u.CPU.Used / *u.CPU.Total * 100, Memory: *u.Memory.Used / *u.Memory.Total * 100,
		AvailableMiB: int64(*u.Memory.Total-*u.Memory.Used) >> 20, Pressure: "normal", MemoryPSI: u.MemoryPSI}
	if u.OOMKills != nil && previous != nil && *u.OOMKills > *previous {
		s.OOMKills = *u.OOMKills - *previous
	}
	for i, band := range []string{"elevated", "high", "critical"} {
		if s.CPU >= float64(p.CPUThresholds[i]) || s.Memory >= float64(p.MemoryThresholds[i]) {
			s.Pressure = band
		}
	}
	if u.MemoryPSI != nil && *u.MemoryPSI >= 1 && s.Pressure != "critical" {
		s.Pressure = "high"
	}
	// vmstat counts cgroup-local OOMs too. Require corroborating host
	// pressure before escalating to Critical. An isolated event still
	// inhibits capacity growth until normal samples return.
	if s.OOMKills > 0 && s.Pressure == "normal" {
		s.Pressure = "elevated"
	}
	hostOOM := s.OOMKills > 0 && (s.Memory >= float64(p.MemoryThresholds[1]) || u.MemoryPSI != nil && *u.MemoryPSI >= 1)
	if hostOOM || u.MemoryPSI != nil && *u.MemoryPSI >= 5 || s.AvailableMiB <= int64(p.MinAvailableMiB) {
		s.Pressure = "critical"
	}
	return s
}

// Each sample contributes to every threshold it meets. Alternating High and
// Critical therefore qualifies as sustained High, never sustained Critical.
// Normal has a separate streak, so recovery requires consecutive healthy reads.
func (h *host) recordPressure(band string) {
	level := pressureLevel[band]
	for i := range h.streaks {
		if i == 0 && level == 0 || i > 0 && level >= i {
			h.streaks[i] = min(h.streaks[i]+1, h.Policy.Samples)
		} else {
			h.streaks[i] = 0
		}
	}
}

func (h *host) decisionPressure() (string, int) {
	level := pressureLevel[h.sample.Pressure]
	for i := level; i >= 1; i-- {
		if h.streaks[i] >= h.Policy.Samples {
			return [...]string{"normal", "elevated", "high", "critical"}[i], h.streaks[i]
		}
	}
	return h.sample.Pressure, h.streaks[level]
}
