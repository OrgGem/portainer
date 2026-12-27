package adaptive

import (
	"github.com/docker/docker/api/types/container"
	"testing"
)

func TestMemoryStopRequiresPositiveConfirmation(t *testing.T) {
	const id = "one"
	makeInspect := func() container.InspectResponse {
		return container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{
			ID: id, Name: "/worker", State: &container.State{Status: container.StateExited},
			HostConfig: &container.HostConfig{RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled}},
		}, Config: &container.Config{Image: "worker:1"}}
	}
	if !stoppedForMemory(makeInspect(), id) {
		t.Fatal("exited container with disabled restart should be settled")
	}
	for name, modify := range map[string]func(*container.InspectResponse){
		"unknown":             func(v *container.InspectResponse) { v.ContainerJSONBase = nil },
		"replaced":            func(v *container.InspectResponse) { v.ID = "other" },
		"missing-state":       func(v *container.InspectResponse) { v.State = nil },
		"missing-host-config": func(v *container.InspectResponse) { v.HostConfig = nil },
		"restarting":          func(v *container.InspectResponse) { v.State.Restarting = true },
		"running":             func(v *container.InspectResponse) { v.State.Running = true },
		"paused":              func(v *container.InspectResponse) { v.State.Paused = true },
		"restart-enabled":     func(v *container.InspectResponse) { v.HostConfig.RestartPolicy.Name = "always" },
		"created":             func(v *container.InspectResponse) { v.State.Status = "created" },
		"dead":                func(v *container.InspectResponse) { v.State.Dead = true },
	} {
		t.Run(name, func(t *testing.T) {
			v := makeInspect()
			modify(&v)
			if stoppedForMemory(v, id) {
				t.Fatal("unsafe state marked as confirmed")
			}
		})
	}
}

func TestMemoryProcessVerification(t *testing.T) {
	target := MemoryItem{ID: "one", Name: "worker", Stack: "project", Service: "worker"}
	makeInspect := func() container.InspectResponse {
		return container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{
			ID: target.ID, Name: "/" + target.Name, State: &container.State{Status: container.StateRunning, Running: true, StartedAt: "2026-01-01T00:00:00Z", Pid: 1000},
			HostConfig: &container.HostConfig{},
		}, Config: &container.Config{Image: "worker:1", Labels: map[string]string{"com.docker.compose.project": target.Stack, "com.docker.compose.service": target.Service}}}
	}
	if !verifiedProcess(target, makeInspect()) {
		t.Fatal("normal worker rejected")
	}
	for name, modify := range map[string]func(*container.InspectResponse){
		"no-config":   func(v *container.InspectResponse) { v.Config = nil },
		"replaced":    func(v *container.InspectResponse) { v.ID = "two" },
		"renamed":     func(v *container.InspectResponse) { v.Name = "/different" },
		"new-service": func(v *container.InspectResponse) { v.Config.Labels["com.docker.compose.service"] = "web" },
		"new-stack":   func(v *container.InspectResponse) { v.Config.Labels["com.docker.compose.project"] = "other" },
		"invalid-pid": func(v *container.InspectResponse) { v.State.Pid = 0 },
		"changed":     func(v *container.InspectResponse) { v.State.Restarting = true },
		"auto-remove": func(v *container.InspectResponse) { v.HostConfig.AutoRemove = true },
		"exempt":      func(v *container.InspectResponse) { v.Config.Labels["io.portainer.memory.protected"] = "true" },
		"agent":       func(v *container.InspectResponse) { v.Config.Image = "portainer/agent:2.45.5" },
		"server":      func(v *container.InspectResponse) { v.Config.Image = "orggem/portainer:latest" },
	} {
		t.Run(name, func(t *testing.T) {
			v := makeInspect()
			modify(&v)
			if verifiedProcess(target, v) {
				t.Fatal("unsafe process accepted")
			}
		})
	}
}
