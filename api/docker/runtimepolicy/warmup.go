package runtimepolicy

import "time"

// A replacement can appear in Docker well before the application faults its
// pages back in. Keep a ceiling on newly observed free RAM, not a second debit:
// when the measured value falls, the same growth must not be charged twice.
// A fresh sample, rather than a wall clock timer alone, releases the ceiling.
const startupWindow = 2 * time.Minute

type startupBudget struct {
	committedAt time.Time
	limitMiB    int64
}

func (b startupBudget) available(at time.Time, measured int64) int64 {
	if at.After(b.committedAt) && at.Before(b.committedAt.Add(startupWindow)) {
		return min(measured, b.limitMiB)
	}
	return measured
}

func (g *hostGate) usableMiB() int64 {
	return g.startup.available(g.sampleAt, g.availableMiB)
}

// AvailableForGrowth applies the same ceiling to the adaptive planner before
// the new reading is published. Keep the original measurement for display.
func AvailableForGrowth(id string, at time.Time, measured int64) int64 {
	registry.Lock()
	defer registry.Unlock()
	return registry.startup[id].available(at, measured)
}

// Caller holds the registry lock. Same-sample commitments have already
// accumulated in spent. An older reading is covered by debt() instead.
func (g *hostGate) protectStartup(id string) {
	left := max(0, g.usableMiB()*mib-g.spent)
	registry.startup[id] = startupBudget{committedAt: g.lastCommit, limitMiB: left / mib}
}
