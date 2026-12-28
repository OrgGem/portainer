package runtimepolicy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/pkg/buildtrace"
)

// BuildPlan contains the limits that must stay valid until BuildKit starts.
// A sampler refresh with identical limits does not invalidate a plan.
type BuildPlan struct {
	Build           portainer.ComposeBuildPolicy
	Runtime         portainer.RuntimeResourcePolicy
	reserveMemory   int
	minAvailableMiB int
}

// DaemonBuildPlan is resolved at the front of the shared Docker daemon
// queue. Local and Agent URLs for the same engine must see the same limits.
func DaemonBuildPlan(daemonID string, global portainer.ComposeBuildPolicy, loadRuntime func() (portainer.RuntimeResourcePolicy, error)) (BuildPlan, error) {
	plan := BuildPlan{Build: global.Normalized()}
	if err := global.Validate(); err != nil {
		return plan, err
	}
	g := currentGate(daemonID)
	if g == nil {
		return plan, nil
	}
	runtime, err := loadRuntime()
	if err != nil {
		return plan, err
	}
	plan.Build = EffectiveBuildPolicy(global, g.policy)
	plan.Runtime = g.effectivePolicy(runtime)
	plan.reserveMemory = g.policy.ReserveMemory
	plan.minAvailableMiB = g.policy.MinAvailableMiB
	return plan, plan.Runtime.Validate()
}

// Only temporary shortages carry a wakeup channel. Capture it from the same
// measurement that refused admission so a publication cannot be missed.
type buildShortage struct {
	error
	changed <-chan struct{}
}

// BuildWait belongs to one queue ticket. A new measurement retries admission
// with fresh settings, never a reduced budget derived from the shortfall.
type BuildWait struct {
	deadline time.Time
}

// Wait returns nil to retry, or a terminal error. Call after releasing all
// admission locks. Pressure and allocation shortages share one deadline.
func (w *BuildWait) Wait(ctx context.Context, err error) error {
	var shortage *buildShortage
	if !errors.As(err, &shortage) {
		return err
	}
	if w.deadline.IsZero() {
		w.deadline = time.Now().Add(90 * time.Second)
		buildtrace.Stage(ctx, "build.capacity", "waiting", "host_capacity")
	}
	ctx, cancel := context.WithDeadline(ctx, w.deadline)
	defer cancel()
	select {
	case <-ctx.Done():
	case <-shortage.changed:
	}
	if cause := ctx.Err(); cause != nil {
		return fmt.Errorf("waiting for managed builder capacity (%v): %w", shortage, cause)
	}
	return nil
}

func (g *hostGate) buildPressure() error {
	if g.policy.Mode == "hybrid" && (g.pressure == "high" || g.pressure == "critical") {
		return &buildShortage{fmt.Errorf("Docker host pressure is %s", g.pressure), g.changed}
	}
	if g.availableMiB <= int64(g.policy.MinAvailableMiB) {
		return &buildShortage{errors.New("host memory is at or below the configured minimum available"), g.changed}
	}
	return nil
}

// CheckBuildCapacity runs before a builder-specific Docker call. Memory may
// be zero before the available-memory probe. ReserveBuild checks the actual
// budget again against the inventory while holding the host admission lock.
func CheckBuildCapacity(info system.Info, p portainer.RuntimeResourcePolicy, cpuNano, memory int64) error {
	g := currentGate(info.ID)
	if g == nil {
		return nil
	}
	if err := g.validate(); err != nil {
		return err
	}
	cpu, ram := HostBudget(info, p, g.policy)
	if cpuNano > cpu || memory > ram {
		return errors.New("managed builder exceeds the Docker host CPU or memory ceiling; lower the build limits in resource settings")
	}
	return g.buildPressure()
}
