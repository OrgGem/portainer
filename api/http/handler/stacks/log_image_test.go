package stacks

import (
	"context"
	"errors"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/google/uuid"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestCollectorImageMaintenance(t *testing.T) {
	reg := collectorRegistration{ContainerID: "old", Paused: true, SyncState: "Paused", AppliedRevision: 2, DesiredRevision: 2}
	cfg := logexport.Config{}
	require.Equal(t, previousImage, maintenanceTarget(reg, cfg, "downgrade", ""))
	require.Empty(t, maintenanceTarget(reg, cfg, "upgrade", ""))
	reg.InstalledImage = previousImage
	require.Equal(t, collectorImage, maintenanceTarget(reg, cfg, "upgrade", ""))
	require.Empty(t, maintenanceTarget(reg, cfg, "downgrade", ""))
	require.Empty(t, maintenanceTarget(reg, logexport.Config{Rules: []logexport.Rule{{EnabledBy: 2}}}, "upgrade", ""))

	// Custom private registry image replacement works without hardcoded image names or digests.
	custom := reg
	custom.InstalledImage = "registry.local:5000/infra/vector:0.63.0-alpine"
	require.Equal(t, "registry.local:5000/infra/vector:0.64.0-alpine", maintenanceTarget(custom, cfg, "upgrade", "registry.local:5000/infra/vector:0.64.0-alpine"))
	require.Empty(t, maintenanceTarget(custom, cfg, "upgrade", "registry.local:5000/infra/vector:0.63.0-alpine"))
	require.Empty(t, maintenanceTarget(custom, cfg, "upgrade", "bad image with spaces"))

	for _, deny := range []func(*collectorRegistration){
		func(r *collectorRegistration) { r.Paused = false },
		func(r *collectorRegistration) { r.InstalledImage = "unapproved" },
		func(r *collectorRegistration) { r.ActiveRoutes = []string{"pending"} },
		func(r *collectorRegistration) { r.StoppingRules = []string{"not-stopped"} },
		func(r *collectorRegistration) { r.PendingStop = true },
		func(r *collectorRegistration) { r.DesiredRevision++ },
		func(r *collectorRegistration) { r.LocalExportRoot = "/exports" },
		func(r *collectorRegistration) { r.ImageChange = &logexport.ImageChange{} },
	} {
		c := reg
		deny(&c)
		require.Empty(t, maintenanceTarget(c, cfg, "upgrade", ""))
	}
}

type imageLab struct {
	items      map[string]container.InspectResponse
	breakAfter string
	ops        []string
}

func (l *imageLab) record(op string) error {
	l.ops = append(l.ops, op)
	if op == l.breakAfter {
		return errors.New("lost Docker response")
	}
	return nil
}
func (l *imageLab) ContainerInspect(_ context.Context, name string) (container.InspectResponse, error) {
	for _, v := range l.items {
		if v.ID == name || v.Name == "/"+name {
			return v, nil
		}
	}
	return container.InspectResponse{}, errdefs.ErrNotFound
}
func (l *imageLab) ContainerRename(_ context.Context, id, name string) error {
	l.items[id].Name = "/" + name
	return l.record("rename " + id)
}
func (l *imageLab) ContainerStop(_ context.Context, id string, _ container.StopOptions) error {
	l.items[id].State.Running = false
	return l.record("stop " + id)
}
func (l *imageLab) ContainerRemove(_ context.Context, id string, opts container.RemoveOptions) error {
	if opts.Force || opts.RemoveVolumes || l.items[id].State.Running {
		return errors.New("unsafe removal")
	}
	delete(l.items, id)
	return l.record("remove " + id)
}

func imageFixture() (*imageLab, collectorRegistration) {
	ch := &logexport.ImageChange{Token: uuid.NewString(), FromID: "old", FromImage: collectorImage, TargetImage: previousImage}
	reg := collectorRegistration{ContainerID: "old", InstalledImage: collectorImage, Volume: "vol", Paused: true, SyncState: "Paused", ImageChange: ch}
	item := func(id, name, ref string, running bool) container.InspectResponse {
		return container.InspectResponse{
			ContainerJSONBase: &container.ContainerJSONBase{ID: id, Name: "/" + name, State: &container.State{Running: running}},
			Config:            &container.Config{Image: ref, Labels: map[string]string{collectorLabel: "1", changeLabel: ch.Token}},
			Mounts:            []container.MountPoint{{Destination: "/config", Name: "vol-config"}, {Destination: "/var/lib/vector", Name: "vol-data", RW: true}, {Destination: "/exports", Name: "vol", RW: true}},
		}
	}
	return &imageLab{items: map[string]container.InspectResponse{
		"old":  item("old", backupName(ch), collectorImage, false),
		"next": item("next", collectorName, previousImage, true),
	}}, reg
}

func TestCollectorImageRecovery(t *testing.T) {
	for _, lost := range []string{"stop next", "remove next", "rename old", "remove old"} {
		t.Run(lost, func(t *testing.T) {
			l, reg := imageFixture()
			l.breakAfter = lost
			if lost == "remove old" {
				reg.ContainerID, reg.InstalledImage = "next", previousImage
				l.items["next"].State.Running = false
			}
			require.Error(t, recoverImage(t.Context(), l, 1, reg))
			// Simulate process loss before the journal was cleared.
			l.breakAfter = ""
			require.NoError(t, recoverImage(t.Context(), l, 1, reg))
			require.Len(t, l.items, 1)
			require.Equal(t, "/"+collectorName, l.items[reg.ContainerID].Name)
			require.False(t, l.items[reg.ContainerID].State.Running)
			before := len(l.ops)
			require.NoError(t, recoverImage(t.Context(), l, 1, reg))
			require.Len(t, l.ops, before)
		})
	}
	for _, foreign := range []func(*imageLab){
		func(l *imageLab) { l.items["next"].Config.Labels[changeLabel] = "foreign" },
		func(l *imageLab) { l.items["next"].Config.Image = "other" },
		func(l *imageLab) { l.items["old"].Name = "/renamed" },
		func(l *imageLab) { l.items["next"].Mounts[0].Name = "other" },
		func(l *imageLab) { l.items["old"].State.Running = true },
	} {
		l, reg := imageFixture()
		foreign(l)
		require.Error(t, recoverImage(t.Context(), l, 1, reg))
		require.Empty(t, l.ops)
	}
}

func TestCollectorCustomImageRecovery(t *testing.T) {
	fromImg := "registry.internal/team/vector:0.63.0-alpine"
	toImg := "registry.internal/team/vector:0.64.0-alpine"
	ch := &logexport.ImageChange{Token: uuid.NewString(), FromID: "old", FromImage: fromImg, TargetImage: toImg}
	reg := collectorRegistration{ContainerID: "next", InstalledImage: toImg, Volume: "vol", Paused: true, SyncState: "Paused", ImageChange: ch}
	item := func(id, name, ref string) container.InspectResponse {
		return container.InspectResponse{
			ContainerJSONBase: &container.ContainerJSONBase{ID: id, Name: "/" + name, State: &container.State{Running: false}},
			Config:            &container.Config{Image: ref, Labels: map[string]string{collectorLabel: "1", changeLabel: ch.Token}},
			Mounts:            []container.MountPoint{{Destination: "/config", Name: "vol-config"}, {Destination: "/var/lib/vector", Name: "vol-data", RW: true}, {Destination: "/exports", Name: "vol", RW: true}},
		}
	}
	l := &imageLab{items: map[string]container.InspectResponse{
		"old":  item("old", backupName(ch), fromImg),
		"next": item("next", collectorName, toImg),
	}}
	require.NoError(t, recoverImage(t.Context(), l, 1, reg))
	require.Len(t, l.items, 1)
	require.Equal(t, toImg, l.items["next"].Config.Image)
}
