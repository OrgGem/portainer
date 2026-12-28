package runtimepolicy

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	portainer "github.com/portainer/portainer/api"
)

// Compose slots count whole operations, never CPU or memory. Runtime and
// builder reservations are accounted for by their existing admission paths.
type slotState struct {
	active         int
	lastCompletion time.Time
}

var slots = struct {
	sync.Mutex
	byDaemon map[string]slotState
}{byDaemon: make(map[string]slotState)}

type composeSlotKey struct{}
type composeSlot struct {
	global portainer.DeploymentPolicy
	daemon string
	closed bool
}

// WithComposeDeployment scopes a single deployment across Pull and Up. The
// binding happens on the real Compose client, including through an Agent proxy.
// A disabled policy adds no Docker requests or restrictions.
func WithComposeDeployment(ctx context.Context, global portainer.DeploymentPolicy) (context.Context, func()) {
	if !global.Enabled {
		return ctx, func() {}
	}
	slot := &composeSlot{global: global}
	return context.WithValue(ctx, composeSlotKey{}, slot), slot.release
}

func (s *composeSlot) release() {
	slots.Lock()
	defer slots.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	if s.daemon == "" {
		return
	}
	state := slots.byDaemon[s.daemon]
	state.active--
	state.lastCompletion = time.Now()
	slots.byDaemon[s.daemon] = state
}

// AdmitComposePhase does not wait while holding stack or identity locks.
// A new attempt rechecks the current global and daemon policies. A previously
// admitted deployment retains its slot even if concurrency is reduced.
func AdmitComposePhase(ctx context.Context, cli Client) error {
	slot, ok := ctx.Value(composeSlotKey{}).(*composeSlot)
	if !ok {
		return nil
	}
	if err := slot.global.Validate(); err != nil {
		return err
	}
	inspect, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	info, err := cli.Info(inspect)
	if err != nil {
		return fmt.Errorf("cannot identify Compose deployment host: %w", err)
	}
	if info.ID == "" {
		return errors.New("missing Docker host identity for deployment")
	}
	slots.Lock()
	defer slots.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if slot.closed {
		return errors.New("Compose deployment has already finished")
	}
	if slot.daemon != "" && slot.daemon != info.ID {
		return errors.New("Docker host changed between deployment phases")
	}
	if info.OSType != "linux" || (info.Swarm.LocalNodeState != "" && info.Swarm.LocalNodeState != "inactive") {
		return errors.New("deployment limits require standalone Linux Docker")
	}
	p := slot.global
	if gate := currentGate(info.ID); gate != nil {
		if err := gate.validate(); err != nil {
			return err
		}
		if err := gate.buildPressure(); err != nil {
			return fmt.Errorf("deployment paused, retry after host recovery: %w", err)
		}
		p = EffectiveDeploymentPolicy(p, gate.policy)
	}
	if slot.daemon != "" {
		return nil
	}
	now := time.Now()
	// Cooldowns are bounded to one hour. Discard older idle daemon IDs.
	for id, state := range slots.byDaemon {
		if state.active == 0 && now.Sub(state.lastCompletion) >= time.Hour {
			delete(slots.byDaemon, id)
		}
	}
	state := slots.byDaemon[info.ID]
	if state.active >= p.MaxConcurrentDeployments {
		return fmt.Errorf("Docker host has reached its limit of %d concurrent deployments; retry after a deployment finishes", p.MaxConcurrentDeployments)
	}
	if left := time.Duration(p.CooldownSeconds)*time.Second - now.Sub(state.lastCompletion); left > 0 {
		return fmt.Errorf("Docker host deployment cooldown is active; retry in %d seconds", 1+(left-1)/time.Second)
	}
	state.active++
	slots.byDaemon[info.ID] = state
	slot.daemon = info.ID
	return nil
}
