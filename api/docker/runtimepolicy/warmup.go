package runtimepolicy

import "time"

// A replacement can appear in Docker well before the application faults its
// pages back in. Keep a ceiling on newly observed free RAM, not a second debit:
// when the measured value falls, the same growth must not be charged twice.
// A fresh sample, rather than a wall clock timer alone, releases the ceiling.
const startupWindow = 2 * time.Minute

// The last verified measurement and its charges outlive the gate's current
// health. A missing reading must neither erase them nor act like zero free RAM.
type memoryAccount struct {
	measuredAt  time.Time
	recheckedAt time.Time // a partial memory recheck never refreshes the pressure sample
	baseMiB     int64     // verified RAM after any ceiling in force at measurement
	spent       int64
	credited    int64 // portion at risk if an in-flight sample arrives after Close
	lastCommit  time.Time
	startup     startupBudget
}

type startupBudget struct {
	committedAt    time.Time
	limitMiB       int64
	awaitingSample bool
}

// Caller holds registry.Lock. Never expose this pointer outside the lock.
func accountFor(id string) *memoryAccount {
	if g := registry.gates[id]; g != nil {
		return &g.memoryAccount
	}
	return registry.suspended[id]
}

// A replacement can discover lower available RAM than the periodic sample.
// Keep the existing charges and gate expiry. A periodic measurement started
// before this recheck cannot release the lower ceiling on late delivery.
func capRecheckedMemory(id string, bytes int64) {
	registry.Lock()
	defer registry.Unlock()
	if g := registry.gates[id]; g != nil {
		g.baseMiB = min(g.baseMiB, bytes/mib)
		g.availableMiB = min(g.availableMiB, g.baseMiB)
		g.recheckedAt = time.Now()
	}
}

// Caller holds registry.Lock. Both the planner and publisher see the same
// ceiling, even when a deployment had no earlier measurement to debit.
func (m *memoryAccount) available(at time.Time, measured int64) int64 {
	if !at.After(m.recheckedAt) {
		measured = min(measured, m.baseMiB)
	}
	b := &m.startup
	if b.committedAt.IsZero() || !at.Before(b.committedAt.Add(startupWindow)) {
		return measured
	}
	if !at.After(b.committedAt) {
		if b.awaitingSample {
			return measured
		}
		// An in-flight reading is still charged by debt(). Add those bytes
		// back to the ceiling only, preserving any earlier startup cap.
		return min(measured, b.limitMiB+m.debt(at)/mib)
	}
	if b.awaitingSample {
		b.limitMiB = max(0, measured*mib-m.spent) / mib
		b.awaitingSample = false
	}
	return min(measured, b.limitMiB)
}

// The controller may have sampled before it acquired the admission lock.
// Carry all subsequent debits forward until a newer measurement covers them.
func (m *memoryAccount) recordSample(at time.Time, measured, planned int64) {
	m.baseMiB = min(m.available(at, measured), planned)
	m.spent = m.debt(at)
	if at.After(m.measuredAt) {
		m.credited = 0
		if at.After(m.lastCommit) {
			m.lastCommit = time.Time{}
		}
	}
	m.measuredAt = at
}

func (g *hostGate) usableMiB() int64 {
	return g.baseMiB
}

// AvailableForGrowth applies the same ceiling to the adaptive planner before
// the new reading is published. Keep the original measurement for display.
func AvailableForGrowth(id string, at time.Time, measured int64) int64 {
	registry.Lock()
	defer registry.Unlock()
	if m := accountFor(id); m != nil {
		// A failed planning pass must not establish a first measurement.
		snapshot := *m
		return snapshot.available(at, measured)
	}
	return measured
}

// Caller holds the registry lock. Same-sample commitments have already
// accumulated in spent. An older reading is covered by debt() instead.
func (m *memoryAccount) protectStartup() {
	// A deployment admitted under global limits alone may predate the
	// first enforcing sample. Hold its bytes against the first observation.
	m.startup = startupBudget{
		committedAt:    m.lastCommit,
		limitMiB:       max(0, m.baseMiB*mib-m.spent) / mib,
		awaitingSample: m.measuredAt.IsZero(),
	}
}
