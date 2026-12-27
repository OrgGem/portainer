package adaptive

import (
	"fmt"

	"github.com/docker/docker/api/types/container"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

// A new policy or server starts without any proof. Docker IDs and allocation
// labels are immutable. Carry the result across batches only for the same ID,
// label and state. An unreadable Inspect must supersede a previous success.
type managedCheck struct {
	label, state string
	problem      string
}

const (
	awaitingCheck = "awaiting verification"
	unknownLimit  = "could not verify Docker limits"
	limitDrift    = "CPU or memory is unlimited or exceeds the allocation"
)

func (h *host) trackManaged(items []container.Summary) {
	next := make(map[string]managedCheck, len(h.managed))
	for _, item := range items {
		label, managed := item.Labels[runtimepolicy.Label]
		check, known := h.managed[item.ID]
		if !managed && !known {
			continue
		}
		if !managed || label == "" || len(label) > 64 || item.ID == "" {
			// Losing a label in a later list is not proof of removal.
			check = managedCheck{problem: unknownLimit}
		} else if !known || label != check.label || item.State != check.state {
			check = managedCheck{label: label, state: item.State, problem: awaitingCheck}
		}
		next[item.ID] = check
	}
	h.managed = next
}

func (h *host) markManaged(id, problem string) {
	if check, ok := h.managed[id]; ok {
		check.problem = problem
		h.managed[id] = check
	}
}

func (h *host) managedWarning() string {
	waiting := 0
	var id, problem string
	for key, check := range h.managed {
		switch check.problem {
		case "":
		case awaitingCheck:
			waiting++
		default:
			if problem == "" || key < id {
				id, problem = key, check.problem
			}
		}
	}
	if problem != "" {
		return fmt.Sprintf("Managed allocation for container %.12s: %s.", id, problem)
	}
	if waiting > 0 {
		return fmt.Sprintf("Checking managed allocations (%d remaining).", waiting)
	}
	return ""
}

func fitsAllocation(current Limits, cpu, memory int64) bool {
	actual, err := runtimepolicy.CPUCeiling(current.NanoCPUs, current.CPUQuota, current.CPUPeriod)
	return err == nil && actual > 0 && actual <= cpu && current.Memory > 0 && current.Memory <= memory
}

// Keep enough identity to reject a different process before or after an
// automatic write. Never retain an Inspect response or container environment.
type processIdentity struct {
	name, started, label string
	pid, restarts        int
	networks             string
}

type observedLimits struct {
	limits  Limits
	process processIdentity
}

func observation(item container.InspectResponse, networks string) observedLimits {
	var label string
	if item.Config != nil {
		label = item.Config.Labels[runtimepolicy.Label]
	}
	return observedLimits{LimitsFrom(item.HostConfig), processIdentity{
		name: item.Name, started: item.State.StartedAt, pid: item.State.Pid, restarts: item.RestartCount,
		label: label, networks: networks,
	}}
}

func (s workloadSnapshot) observeCandidate(v candidate, check managedCheck) (observedLimits, bool) {
	if v.Managed && (v.ID == "" || check.label == "") {
		return observedLimits{}, false
	}
	if current, ok := s.confirmed[v.ID]; ok {
		return current, !v.Managed || current.process.label == check.label
	}
	item, err := s.inspect(v.ID)
	if err != nil || item.ContainerJSONBase == nil || item.ID != v.ID || item.State == nil || item.HostConfig == nil {
		return observedLimits{}, false
	}
	if v.Managed && (item.Config == nil || item.Config.Labels[runtimepolicy.Label] != check.label) {
		return observedLimits{}, false
	}
	if !v.auditOnly && !running(item) {
		return observedLimits{}, false
	}
	return observation(item, ""), true
}
