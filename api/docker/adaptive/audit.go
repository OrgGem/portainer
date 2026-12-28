package adaptive

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/portainer/portainer/pkg/memorypriority"
)

// The policy is durable by the time this runs. Do not confuse policy edits
// (including Observe Only) with an actual Docker update.
func policyAudit(ctx context.Context, id string, old, next saved) {
	trace.Enrich(ctx, func(e *audit.Event) {
		e.HostID = id
		e.Revision = strconv.FormatInt(next.Revision, 10)
		diffPolicy(e, old.Policy, next.Policy)
	})
}

func diffPolicy(e *audit.Event, a, b runtimepolicy.AdaptivePolicy) {
	trace.Change(e, "mode", a.Mode, b.Mode)
	trace.ChangeInt(e, "reserveMemoryPercent", a.ReserveMemory, b.ReserveMemory)
	trace.ChangeInt(e, "reserveCPUPercent", a.ReserveCPU, b.ReserveCPU)
	trace.ChangeInt(e, "minAvailableMiB", a.MinAvailableMiB, b.MinAvailableMiB)
	trace.ChangeInt(e, "intervalSeconds", a.IntervalSeconds, b.IntervalSeconds)
	trace.ChangeInt(e, "cooldownSeconds", a.CooldownSeconds, b.CooldownSeconds)
	trace.ChangeInt(e, "containerCPUPercent", a.Overrides.CPUPercent, b.Overrides.CPUPercent)
	trace.ChangeInt(e, "containerMemoryPercent", a.Overrides.MemoryPercent, b.Overrides.MemoryPercent)
	trace.ChangeInt(e, "buildCPUPercent", a.Overrides.BuildCPUPercent, b.Overrides.BuildCPUPercent)
	trace.ChangeInt(e, "buildMemoryPercent", a.Overrides.BuildMemoryPercent, b.Overrides.BuildMemoryPercent)
	trace.ChangeInt(e, "maxConcurrentBuilds", a.Overrides.MaxConcurrentBuilds, b.Overrides.MaxConcurrentBuilds)
	trace.ChangeInt(e, "maxConcurrentDeployments", a.Overrides.MaxConcurrentDeployments, b.Overrides.MaxConcurrentDeployments)
	trace.ChangeInt(e, "deploymentCooldownSeconds", a.Overrides.DeploymentCooldownSeconds, b.Overrides.DeploymentCooldownSeconds)
	if !slices.Equal(a.Rules, b.Rules) {
		trace.Change(e, "priorityRules", "", "changed")
	}
	protection := func(p *memorypriority.Policy) memorypriority.Policy {
		if p == nil {
			return memorypriority.Policy{Mode: "disabled"}
		}
		return *p
	}
	prev, now := protection(a.MemoryProtection), protection(b.MemoryProtection)
	trace.Change(e, "memoryProtection", prev.Mode, now.Mode)
	trace.Change(e, "memoryThresholdsMiB", fmt.Sprint(prev.ThresholdsMiB), fmt.Sprint(now.ThresholdsMiB))
	if !slices.Equal(prev.KeepOrder, now.KeepOrder) {
		trace.Change(e, "memoryKeepOrder", "", "changed")
	}
}

func (h *host) resourceEvent(daemon, action, id, name, result string) audit.Event {
	e := audit.Event{Category: "resource", Actor: audit.Actor{Type: "system", Name: "Resource controller"}, EnvironmentID: int(h.Owner), HostID: daemon, Action: action, Result: result,
		Revision: strconv.FormatInt(h.Revision, 10), TargetType: "host", TargetID: daemon}
	if id != "" {
		e.TargetType = "container"
		e.ContainerID = id
		e.TargetID = id
		e.TargetName = name
	}
	return e
}

func (h *host) auditLimits(daemon, action string, v Workload) {
	if !audit.EnabledFor("resource") {
		return
	}
	e := h.resourceEvent(daemon, action, v.ID, v.Name, "succeeded")
	before, after := v.Current, v.Proposed
	trace.Change(&e, "nanoCPUs", fmt.Sprint(cpuLimit(before)), fmt.Sprint(cpuLimit(after)))
	trace.Change(&e, "cpuShares", fmt.Sprint(before.CPUShares), fmt.Sprint(after.CPUShares))
	trace.Change(&e, "memoryBytes", fmt.Sprint(before.Memory), fmt.Sprint(after.Memory))
	trace.Change(&e, "reservationBytes", fmt.Sprint(before.MemoryReservation), fmt.Sprint(after.MemoryReservation))
	audit.Record(e)
}

func (h *host) auditPressure(daemon, previous string) {
	if previous == h.sample.Pressure || !audit.EnabledFor("resource") {
		return
	}
	e := h.resourceEvent(daemon, "host.pressure", "", "", "succeeded")
	if h.sample.Pressure == "unavailable" {
		e.Action = "host.sample.unavailable"
		e.Result = "unknown"
	}
	trace.Change(&e, "pressure", previous, h.sample.Pressure)
	audit.Record(e)
}
