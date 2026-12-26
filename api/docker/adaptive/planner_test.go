package adaptive

import (
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/stretchr/testify/require"
)

func plannerFixture() (runtimepolicy.AdaptivePolicy, runtimepolicy.Rule, system.Info, Limits) {
	p := runtimepolicy.DefaultAdaptivePolicy()
	p.Mode = "hybrid"
	rule := runtimepolicy.Rule{Priority: "background"}
	host := system.Info{NCPU: 4, CPUCfsQuota: true, CPUCfsPeriod: true, CPUShares: true, MemTotal: 8 << 30, MemoryLimit: true, SwapLimit: true}
	return p, rule, host, Limits{NanoCPUs: nanoPerCPU, Memory: 1 << 30, MemorySwap: 1 << 30}
}

func TestAdaptivePlanModesAndEligibility(t *testing.T) {
	p, rule, host, orig := plannerFixture()
	sample := Sample{Pressure: "critical"}
	next, _ := Plan(p, rule, sample, host, orig, orig, orig.NanoCPUs, orig.Memory, true)
	require.NotEqual(t, orig, next)
	p.Mode = "observe"
	preview, _ := Plan(p, rule, sample, host, orig, orig, orig.NanoCPUs, orig.Memory, true)
	require.Equal(t, next, preview)
	for _, mode := range []string{"inherit", "static", ""} {
		p.Mode = mode
		got, _ := Plan(p, rule, sample, host, orig, orig, orig.NanoCPUs, orig.Memory, true)
		require.Equal(t, orig, got)
	}
	p.Mode = "hybrid"
	got, reason := Plan(p, rule, sample, host, orig, orig, 0, 0, false)
	require.Equal(t, orig, got)
	require.Contains(t, reason, "Unmanaged")
	got, _ = Plan(p, rule, sample, host, orig, orig, 0, 0, true)
	require.Equal(t, orig, got)
	got, _ = Plan(p, rule, Sample{Pressure: "unavailable"}, host, orig, orig, orig.NanoCPUs, orig.Memory, true)
	require.Equal(t, orig, got)
	got, _ = Plan(p, rule, sample, system.Info{}, orig, orig, orig.NanoCPUs, orig.Memory, true)
	require.Equal(t, orig, got)
	p.CPUQuota, p.CPUWeights, p.MemoryReservation = false, false, false
	got, _ = Plan(p, rule, sample, host, orig, orig, orig.NanoCPUs, orig.Memory, true)
	require.Equal(t, orig, got)
}

func TestAdaptivePlanConvergesAndRecovers(t *testing.T) {
	p, rule, host, orig := plannerFixture()
	for _, tc := range []struct {
		priority string
		shares   int64
		want     [4]int
	}{
		{"critical", 2048, [4]int{100, 100, 100, 100}},
		{"high", 1536, [4]int{100, 100, 100, 100}},
		{"normal", 1024, [4]int{100, 100, 100, 75}},
		{"low", 512, [4]int{100, 100, 75, 50}},
		{"background", 256, [4]int{100, 75, 50, 25}},
	} {
		t.Run(tc.priority, func(t *testing.T) {
			rule.Priority = tc.priority
			current := orig
			prevSoft := orig.Memory
			for i, pressure := range []string{"normal", "elevated", "high", "critical"} {
				for range 10 {
					got, _ := Plan(p, rule, Sample{Pressure: pressure}, host, current, orig, orig.NanoCPUs, orig.Memory, true)
					require.LessOrEqual(t, got.NanoCPUs, current.NanoCPUs)
					require.LessOrEqual(t, current.NanoCPUs-got.NanoCPUs, int64(100_000_000))
					require.Equal(t, orig.Memory, got.Memory)
					require.Equal(t, orig.MemorySwap, got.MemorySwap)
					require.Equal(t, tc.shares, got.CPUShares)
					require.GreaterOrEqual(t, got.MemoryReservation, int64(6<<20))
					require.LessOrEqual(t, got.MemoryReservation, prevSoft)
					_, err := UpdateFor(current, got)
					require.NoError(t, err)
					current, prevSoft = got, got.MemoryReservation
				}
				require.Equal(t, int64(tc.want[i])*10_000_000, current.NanoCPUs)
			}
			// Relief from critical to elevated pressure cannot restore CPU.
			got, _ := Plan(p, rule, Sample{Pressure: "elevated"}, host, current, orig, orig.NanoCPUs, orig.Memory, true)
			require.Equal(t, current.NanoCPUs, got.NanoCPUs)
			for range 10 {
				got, _ := Plan(p, rule, Sample{Pressure: "normal"}, host, current, orig, 2*nanoPerCPU, orig.Memory, true)
				require.Equal(t, min(current.NanoCPUs+100_000_000, orig.NanoCPUs), got.NanoCPUs)
				current = got
			}
			require.Equal(t, orig.NanoCPUs, current.NanoCPUs)
		})
	}
}

func TestAdaptivePlanCPUCeilingsAndFloors(t *testing.T) {
	p, rule, host, orig := plannerFixture()
	rule.MinCPUPercent, rule.MaxCPUPercent = 10, 20 // 0.4 to 0.8 CPUs
	current := orig
	for range 10 {
		got, _ := Plan(p, rule, Sample{Pressure: "critical"}, host, current, orig, orig.NanoCPUs, orig.Memory, true)
		require.LessOrEqual(t, current.NanoCPUs-got.NanoCPUs, int64(80_000_000), "tightening a ceiling must not skip steps")
		current = got
	}
	require.Equal(t, int64(400_000_000), current.NanoCPUs)
	got, _ := Plan(p, rule, Sample{Pressure: "normal"}, host, current, orig, 450_000_000, orig.Memory, true)
	require.Equal(t, int64(445_000_000), got.NanoCPUs) // 10% step of clamped ceiling
	got, _ = Plan(p, rule, Sample{Pressure: "normal"}, host, got, orig, 450_000_000, orig.Memory, true)
	require.Equal(t, int64(450_000_000), got.NanoCPUs)
	// A higher configured floor cannot raise a smaller user-defined limit.
	orig.NanoCPUs = minNano
	got, _ = Plan(p, rule, Sample{Pressure: "normal"}, host, orig, orig, nanoPerCPU, orig.Memory, true)
	require.Equal(t, orig.NanoCPUs, got.NanoCPUs)
}

func TestAdaptivePlanCFSAndAdoption(t *testing.T) {
	p, rule, host, orig := plannerFixture()
	rule.Adopt = true
	current := Limits{}
	got, reason := Plan(p, rule, Sample{Pressure: "normal"}, host, current, current, 0, 0, false)
	require.Zero(t, got.CPUQuota)
	require.Contains(t, reason, "CPU ceiling")
	rule.MaxCPUPercent = 95
	got, reason = Plan(p, rule, Sample{Pressure: "normal"}, host, current, current, 0, 0, false)
	require.Equal(t, int64(320_000), got.CPUQuota) // 80% host cap wins
	require.Zero(t, got.CPUPeriod)
	require.Zero(t, got.NanoCPUs)
	require.Zero(t, got.Memory)
	require.Zero(t, got.MemoryReservation)
	require.Contains(t, reason, "Unlimited RAM")
	update, err := UpdateFor(current, got)
	require.NoError(t, err)
	require.Equal(t, got.CPUQuota, update.CPUQuota)
	require.Zero(t, update.CPUPeriod)
	got, _ = Plan(p, rule, Sample{Pressure: "critical"}, host, got, current, 0, 0, false)
	require.Equal(t, int64(288_000), got.CPUQuota)
	orig.NanoCPUs, orig.CPUPeriod, orig.CPUQuota = 0, 50_000, 30_000
	got, _ = Plan(p, rule, Sample{Pressure: "high"}, host, orig, orig, nanoPerCPU, orig.Memory, true)
	require.Equal(t, int64(27_000), got.CPUQuota)
	require.Equal(t, orig.CPUPeriod, got.CPUPeriod)
	require.Zero(t, got.NanoCPUs)
	orig.CPUQuota = 1000
	got, _ = Plan(p, rule, Sample{Pressure: "critical"}, host, orig, orig, nanoPerCPU, orig.Memory, true)
	require.Equal(t, int64(1000), got.CPUQuota)
}

func TestAdaptivePlanRAMGrowth(t *testing.T) {
	p, rule, host, orig := plannerFixture()
	p.MemoryGrowth = true
	sample := Sample{Pressure: "normal", AvailableMiB: 5000}
	orig.MemoryReservation = 768 << 20
	next := func(s Sample, current Limits, cap int64, managed bool) Limits {
		got, _ := Plan(p, rule, s, host, current, current, nanoPerCPU, cap, managed)
		_, err := UpdateFor(current, got)
		require.NoError(t, err)
		require.Equal(t, current.MemoryReservation, got.MemoryReservation)
		return got
	}
	got := next(sample, orig, 2<<30, true)
	require.Equal(t, orig.Memory+orig.Memory/10, got.Memory)
	require.Equal(t, got.Memory, got.MemorySwap)
	got = next(sample, orig, orig.Memory+1000, true)
	require.Equal(t, orig.Memory+1000, got.Memory)
	p.MinAvailableMiB = 4999
	got = next(sample, orig, 2<<30, true)
	require.Equal(t, orig.Memory+1<<20, got.Memory)
	p.MinAvailableMiB = 5000
	require.Equal(t, orig.Memory, next(sample, orig, 2<<30, true).Memory)
	p.MinAvailableMiB = 1024
	for _, pressure := range []string{"elevated", "high", "critical"} {
		got = next(Sample{Pressure: pressure, AvailableMiB: 5000}, orig, 2<<30, true)
		require.Equal(t, orig.Memory, got.Memory)
	}
	require.Equal(t, orig.Memory, next(Sample{Pressure: "normal", AvailableMiB: 1500}, orig, 2<<30, true).Memory)
	rule.Adopt = true
	require.Equal(t, orig.Memory, next(sample, orig, 2<<30, false).Memory)
	for _, swap := range []int64{-1, 0, 2 << 30} {
		custom := orig
		custom.MemorySwap = swap
		got = next(sample, custom, 2<<30, true)
		require.Equal(t, custom.Memory, got.Memory)
		require.Equal(t, custom.MemorySwap, got.MemorySwap)
	}
	rule.MaxMemoryPercent = 10 // the current limit already exceeds 10% of host RAM
	require.Equal(t, orig.Memory, next(sample, orig, 2<<30, true).Memory)
}

func TestAdaptiveUpdateForFields(t *testing.T) {
	host := &container.HostConfig{
		Resources:     container.Resources{CPUQuota: 20_000, CPUPeriod: 50_000, CPUShares: 512, Memory: 256 << 20, MemorySwap: 256 << 20, MemoryReservation: 64 << 20},
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyAlways},
	}
	current := LimitsFrom(host)
	require.Equal(t, Limits{CPUQuota: 20_000, CPUPeriod: 50_000, CPUShares: 512, Memory: 256 << 20, MemorySwap: 256 << 20, MemoryReservation: 64 << 20}, current)
	target := current
	target.CPUQuota = 18_000
	u, err := UpdateFor(current, target)
	require.NoError(t, err)
	require.Equal(t, container.UpdateConfig{Resources: container.Resources{CPUQuota: 18_000}}, u)
	target = current
	target.Memory, target.MemorySwap = 300<<20, 300<<20
	u, err = UpdateFor(current, target)
	require.NoError(t, err)
	require.Equal(t, container.UpdateConfig{Resources: container.Resources{Memory: 300 << 20, MemorySwap: 300 << 20}}, u)
	for name, modify := range map[string]func(*Limits){
		"switch to nano":               func(l *Limits) { l.NanoCPUs = nanoPerCPU },
		"drop quota":                   func(l *Limits) { l.CPUQuota = -1 },
		"tiny quota":                   func(l *Limits) { l.CPUQuota = 999 },
		"change period":                func(l *Limits) { l.CPUPeriod = 100_000 },
		"clear shares":                 func(l *Limits) { l.CPUShares = 0 },
		"lower RAM":                    func(l *Limits) { l.Memory = 128 << 20; l.MemorySwap = l.Memory },
		"unlimited RAM":                func(l *Limits) { l.Memory = 0 },
		"swap only":                    func(l *Limits) { l.MemorySwap = -1 },
		"clear reservation":            func(l *Limits) { l.MemoryReservation = 0 },
		"reservation above hard limit": func(l *Limits) { l.MemoryReservation = l.Memory + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			target := current
			modify(&target)
			update, err := UpdateFor(current, target)
			require.Error(t, err)
			require.Equal(t, container.UpdateConfig{}, update)
		})
	}
	_, err = UpdateFor(Limits{}, current)
	require.Error(t, err)
}

func TestAdaptivePlanQuotaPrecision(t *testing.T) {
	p, rule, host, orig := plannerFixture()
	p.CPUWeights, p.MemoryReservation = false, false
	sample := Sample{Pressure: "critical"}
	orig.NanoCPUs, orig.CPUQuota, orig.CPUPeriod = 0, 6_000, 12_501
	rule.MinCPUPercent = 10
	current := orig
	for range 10 {
		current, _ = Plan(p, rule, sample, host, current, orig, nanoPerCPU, orig.Memory, true)
	}
	require.Equal(t, int64(5001), current.CPUQuota) // floor 0.4 * 12501 rounded up
	rule.MaxCPUPercent = 10
	current, _ = Plan(p, rule, sample, host, current, orig, nanoPerCPU, orig.Memory, true)
	require.Equal(t, int64(5000), current.CPUQuota) // ceiling wins, rounded down

	orig.CPUPeriod = 1000
	got, reason := Plan(p, rule, sample, host, orig, orig, nanoPerCPU, orig.Memory, true)
	require.Equal(t, orig, got)
	require.Contains(t, reason, "minimum")
	orig.CPUPeriod = 999
	got, reason = Plan(p, rule, sample, host, orig, orig, nanoPerCPU, orig.Memory, true)
	require.Equal(t, orig, got)
	require.Contains(t, reason, "period")

	// A 1s CFS period on a high-core-count host exceeds int64 if converted
	// by multiplying nanocores by the period before dividing.
	host.NCPU = 16_384
	rule.Adopt, rule.MinCPUPercent, rule.MaxCPUPercent = true, 0, 80
	orig = Limits{CPUQuota: -1, CPUPeriod: 1_000_000}
	got, _ = Plan(p, rule, sample, host, orig, orig, 0, 0, false)
	require.Equal(t, int64(11_796_480_000), got.CPUQuota)
	_, err := UpdateFor(orig, got)
	require.NoError(t, err)

	p.StepPercent = 0
	got, _ = Plan(p, rule, sample, host, orig, orig, 0, 0, false)
	require.Equal(t, orig, got)
	require.Equal(t, Limits{}, LimitsFrom(nil))
}
