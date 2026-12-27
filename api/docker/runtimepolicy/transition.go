package runtimepolicy

import (
	"sync"
	"time"

	"github.com/docker/docker/api/types/system"
)

// TracksDeployments keeps the fast path for installations without a resource
// policy. Observe Only tracks the lifetime of operations, not their limits.
func TracksDeployments() bool {
	registry.Lock()
	defer registry.Unlock()
	return len(registry.gates) != 0 || len(registry.observing) != 0 || len(registry.quarantines) != 0
}

// registerUnmetered is called under LockHost, after checking the active gate.
// A transition cannot slip between that check and registering this operation.
// Never hold either lock across a Docker request.
func registerUnmetered(info system.Info) *Admission {
	id := info.ID
	registry.Lock()
	defer registry.Unlock()
	if !registry.observing[id] && (registry.gates[id] != nil || len(registry.quarantines[id]) == 0) {
		return nil
	}
	registry.unmetered[id]++
	return &Admission{info: info, trackingOnly: true, release: sync.OnceFunc(func() {
		registry.Lock()
		defer registry.Unlock()
		registry.unmetered[id]--
		if registry.unmetered[id] == 0 {
			delete(registry.unmetered, id)
			if registry.gates[id] != nil || registry.observing[id] {
				registry.waitFor[id] = time.Now()
			}
		}
	})}
}

// TrackingOnly means the caller must still Close, including on failures, but
// must not alter the manifest, add a label or impose resource limits. Durable
// quarantine restrictions still apply, including after policy deactivation.
func (a *Admission) TrackingOnly() bool { return a != nil && a.trackingOnly }

// WaitingForDeployments is checked while the sampler owns LockHost. After
// the last operation closes, even a successful Docker response might be newer
// than the memory reading (including a cached Agent response).
func WaitingForDeployments(id string, sample time.Time) bool {
	registry.Lock()
	defer registry.Unlock()
	return registry.unmetered[id] != 0 || !sample.After(registry.waitFor[id])
}
