package runtimepolicy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/docker/docker/api/types/system"
)

// Quarantine records the Docker identity and deployment identity together.
// The controller owns durable storage. This index survives gate removal and
// is shared across all Local and Agent aliases of the same daemon.
type Quarantine struct {
	ID, Name, Stack, Service string
}

var ErrQuarantined = errors.New("workload quarantined for host memory protection. An administrator must release it before restarting or redeploying")

// SetQuarantines replaces a daemon's index under the controller's host lock.
func SetQuarantines(daemon string, entries []Quarantine) {
	registry.Lock()
	defer registry.Unlock()
	if len(entries) == 0 {
		delete(registry.quarantines, daemon)
		return
	}
	registry.quarantines[daemon] = slices.Clone(entries)
}

func IsQuarantined(daemon, id string) bool {
	if id == "" {
		return false
	}
	registry.Lock()
	defer registry.Unlock()
	for _, entry := range registry.quarantines[daemon] {
		if entry.ID == id {
			return true
		}
	}
	return false
}

func HasAnyQuarantines() bool {
	registry.Lock()
	defer registry.Unlock()
	return len(registry.quarantines) != 0
}

func HasQuarantines(daemon string) bool {
	registry.Lock()
	defer registry.Unlock()
	return len(registry.quarantines[daemon]) != 0
}

// HasQuarantineGuard keeps lifecycle requests on the fast path when there
// are neither incidents nor a controller that could open one during the call.
func HasQuarantineGuard() bool {
	registry.Lock()
	defer registry.Unlock()
	if len(registry.quarantines) != 0 {
		return true
	}
	for _, g := range registry.gates {
		if protectsMemory(g) {
			return true
		}
	}
	return false
}

func protectsMemory(g *hostGate) bool {
	return g != nil && g.policy.Mode == "hybrid" && g.policy.MemoryProtection != nil && g.policy.MemoryProtection.Mode == "enforce"
}

func GuardsHost(daemon string) bool {
	registry.Lock()
	defer registry.Unlock()
	return len(registry.quarantines[daemon]) != 0 || protectsMemory(registry.gates[daemon])
}

// CheckQuarantine checks an inspected container by full Docker ID and name.
// A desired service has no ID and may reconcile any of its replicas. Do not
// block direct operations on a different, already identified replica. A
// project without a service represents a project-wide deployment.
func CheckQuarantine(daemon string, target Quarantine) error {
	registry.Lock()
	defer registry.Unlock()
	name := strings.TrimPrefix(target.Name, "/")
	for _, entry := range registry.quarantines[daemon] {
		if target.ID != "" && entry.ID == target.ID ||
			name != "" && strings.TrimPrefix(entry.Name, "/") == name ||
			target.ID == "" && target.Stack != "" && entry.Stack == target.Stack && (target.Service == "" || entry.Service == target.Service) {
			return ErrQuarantined
		}
	}
	return nil
}

// BeginLifecycle publishes a short-lived exclusion under the same lock as the
// controller's decision. A remote Compose operation claims its entire project.
// A slow Docker response must not freeze unrelated memory protection decisions.
func BeginLifecycle(ctx context.Context, daemon string, target Quarantine) (*Admission, error) {
	if daemon == "" || target.ID == "" && target.Stack == "" && target.Name == "" {
		return nil, errors.New("unable to identify Docker host or workload for memory protection")
	}
	unlock, err := LockHost(ctx, daemon)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := CheckQuarantine(daemon, target); err != nil {
		return nil, err
	}
	registry.Lock()
	defer registry.Unlock()
	if registry.lifecycles[daemon] == nil {
		registry.lifecycles[daemon] = make(map[*Quarantine]struct{})
	}
	registry.lifecycles[daemon][&target] = struct{}{}
	return &Admission{info: system.Info{ID: daemon}, trackingOnly: true, release: sync.OnceFunc(func() {
		registry.Lock()
		defer registry.Unlock()
		delete(registry.lifecycles[daemon], &target)
		if len(registry.lifecycles[daemon]) == 0 {
			delete(registry.lifecycles, daemon)
		}
	})}, nil
}
