package stacks

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func externalFixture() container.InspectResponse {
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: strings.Repeat("a", 64), Image: "sha256:" + strings.Repeat("e", 64), Name: "/agent", State: &container.State{Running: true}, HostConfig: &container.HostConfig{}},
		Config:            &container.Config{Image: "custom/agent:prod", Labels: map[string]string{}},
		Mounts: []container.MountPoint{
			{Type: mount.TypeVolume, Name: "settings", Destination: "/config"},
			{Type: mount.TypeBind, Source: "/srv/vector/data", Destination: "/var/lib/vector", RW: true},
			{Type: mount.TypeVolume, Name: "logs", Destination: "/exports", RW: true},
			{Type: mount.TypeBind, Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"},
		},
	}
}

func TestExternalIdentity(t *testing.T) {
	v := externalFixture()
	ext, err := inspectExternal(v, "External", false, 1)
	require.NoError(t, err)
	reg := collectorRegistration{ContainerID: v.ID, InstalledImage: v.Config.Image, Volume: "logs", External: ext}
	require.True(t, ownsCollector(v, reg, 1))
	v.Name = "/renamed"
	require.True(t, ownsCollector(v, reg, 1))
	require.Equal(t, v.Image, collectorHelperImage(reg))
	require.Equal(t, "settings", collectorMount(reg, false, false).Source)
	require.True(t, collectorMount(reg, false, true).ReadOnly)
	require.Equal(t, mount.Mount{Type: mount.TypeBind, Source: "/srv/vector/data", Target: "/var/lib/vector"}, collectorMount(reg, true, false))
	for reason, change := range map[string]func(*container.InspectResponse){
		"missing socket":  func(v *container.InspectResponse) { v.Mounts = v.Mounts[:3] },
		"missing exports": func(v *container.InspectResponse) { v.Mounts[2].Destination = "/tmp/logs" },
		"missing config":  func(v *container.InspectResponse) { v.Mounts[0].Destination = "/else" },
		"read-only data":  func(v *container.InspectResponse) { v.Mounts[1].RW = false },
		"overlap":         func(v *container.InspectResponse) { v.Mounts[2].Name = "settings" },
		"bind overlap": func(v *container.InspectResponse) {
			v.Mounts[0] = container.MountPoint{Type: mount.TypeBind, Source: "/srv/vector", Destination: "/config"}
		},
		"system path": func(v *container.InspectResponse) { v.Mounts[1].Source = "/var/lib/docker/volumes" },
		"nested mount": func(v *container.InspectResponse) {
			v.Mounts = append(v.Mounts, container.MountPoint{Destination: "/config/managed.json"})
		},
		"subpath": func(v *container.InspectResponse) {
			v.HostConfig.Mounts = []mount.Mount{{Target: "/config", VolumeOptions: &mount.VolumeOptions{Subpath: "subset"}}}
		},
		"host namespace":   func(v *container.InspectResponse) { v.HostConfig.PidMode = "host" },
		"shared namespace": func(v *container.InspectResponse) { v.HostConfig.PidMode = "container:another" },
		"managed":          func(v *container.InspectResponse) { v.Config.Labels[collectorLabel] = "1" },
		"helper":           func(v *container.InspectResponse) { v.Config.Labels["io.portainer.log-export.helper"] = "true" },
	} {
		t.Run(reason, func(t *testing.T) {
			v := externalFixture()
			change(&v)
			_, err := inspectExternal(v, "External", false, 1)
			require.Error(t, err)
			require.False(t, ownsCollector(v, reg, 1))
		})
	}
	for _, change := range []func(*container.InspectResponse){
		func(v *container.InspectResponse) { v.ID = strings.Repeat("b", 64) },
		func(v *container.InspectResponse) { v.Image = "sha256:" + strings.Repeat("c", 64) },
		func(v *container.InspectResponse) { v.Mounts[0].Name = "new-settings" },
		func(v *container.InspectResponse) { v.Mounts[1].Source = "/srv/vector/new" },
		func(v *container.InspectResponse) { v.Mounts[2].Name = "new-logs" },
	} {
		v := externalFixture()
		change(&v)
		require.False(t, ownsCollector(v, reg, 1))
	}
}

func TestExternalIdleHandoff(t *testing.T) {
	require.True(t, externalIdleFile([]byte(externalBootstrap+"\n")))
	for _, bad := range []string{"{}", "[]", "null", "broken", strings.Replace(externalBootstrap, "/var/lib/vector", "/else", 1), strings.Replace(externalBootstrap, "internal_metrics", "docker_logs", 1)} {
		require.False(t, externalIdleFile([]byte(bad)))
	}
	idle, err := logexport.CollectorConfig(nil)
	require.NoError(t, err)
	confirmed, err := logexport.WithAcknowledgement(idle, 17, uuid.NewString())
	require.NoError(t, err)
	require.True(t, externalIdleFile(confirmed))
	require.False(t, externalIdleFile([]byte(strings.Replace(string(confirmed), "blackhole", "console", 1))))
	f := &simulatedCollector{}
	s := collectorStatus{Running: true, collectorRegistration: collectorRegistration{
		External: &logexport.ExternalCollector{}, HotReload: true, Paused: true, SyncState: "Pending",
		ActiveRoutes: []string{"active"}, DesiredRevision: 3, AppliedRevision: 2, PendingStop: true, StoppingRules: []string{"a"},
		Request: &logexport.RoutingRequest{ID: "abc", Revision: 3},
	}}
	require.False(t, externalIdle(s))
	paused := applyRevision(t.Context(), f, s, idle, nil, f.save)
	require.True(t, externalIdle(paused))
	require.True(t, paused.Running)
	require.Equal(t, "Paused", paused.SyncState)
	require.True(t, routingConfirmed(paused, *s.Request, "stop"))
	require.False(t, routingConfirmed(paused, *s.Request, "start"))
	require.Zero(t, f.stops)
	target := dockerApply{reg: paused.collectorRegistration}
	require.Error(t, target.halt(t.Context()))
	require.Error(t, target.activate(t.Context(), false))
	stopForRevocation(t.Context(), nil, &paused)
	require.True(t, paused.Running)
	require.Contains(t, paused.Problem, "may still be exporting")
}

func TestExternalCollectorAPIGuards(t *testing.T) {
	h, db, _, ep := managedFixture(t)
	h.DockerClientFactory = nil
	ep.Type = portainer.AgentOnDockerEnvironment
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	id := strings.Repeat("a", 64)
	request := func(action, body string, admin bool, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(http.MethodPost, "/stacks/log-mappings/collector?environmentId=1&hostId=host&containerId="+id+"&action="+action, body, admin))
		require.Equal(t, code, w.Code, w.Body.String())
	}
	request("check-external", `{"Name":"Agent"}`, false, 403)
	request("connect", `{"Name":"Agent"}`, true, 400)
	request("check-external", `{"Name":" "}`, true, 400)
	request("check-external", `{"Name":"Agent","Config":"/other"}`, true, 400)
	request("check-external", `{"Name":"Agent","Env":[]}`, true, 400)
	request("connect", `{"Name":"Agent","FileSHA":"BAD"}`, true, 400)
	request("check-external", `{"Name":"Agent"}`, true, 409)
	reg := collectorRegistration{ContainerID: id, HostID: "host", External: &logexport.ExternalCollector{Name: "Agent"}}
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &reg))
	for _, action := range []string{"install", "remove", "upgrade", "downgrade", "revert", "return", "accept", "migrate", "preflight"} {
		require.False(t, externalActionAllowed(action, id, id))
		request(action, "", true, 409)
	}
	for _, action := range []string{"sync", "start", "stop", "disconnect"} {
		require.True(t, externalActionAllowed(action, id, id))
		require.False(t, externalActionAllowed(action, id, ""))
		require.False(t, externalActionAllowed(action, id, "other"))
	}
	request("stop", "", true, 409)
	got, err := h.registration(ep.ID)
	require.NoError(t, err)
	require.True(t, got.Paused)
	require.True(t, got.PendingStop)
	require.Equal(t, "Pending", got.SyncState)
	require.Equal(t, reg.ContainerID, got.ContainerID)
	// A stale external pause cannot stop a managed replacement.
	reg.External = nil
	reg.ContainerID = "replacement"
	require.NoError(t, db.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &reg))
	request("stop", "", true, 409)
	got, err = h.registration(ep.ID)
	require.NoError(t, err)
	require.Equal(t, reg, got)
}

func TestExternalInterruptedPromotion(t *testing.T) {
	cfg, err := logexport.CollectorConfig(nil)
	require.NoError(t, err)
	staged, err := logexport.WithAcknowledgement(cfg, 1, uuid.NewString())
	require.NoError(t, err)
	// Attempt A reached disk but failed to confirm. Attempt B is interrupted
	// before promotion. The next retry must still recognize A on disk.
	f := &simulatedCollector{file: staged, stored: collectorRegistration{
		External: &logexport.ExternalCollector{}, HotReload: true, SyncState: "Pending", DesiredRevision: 2,
		FileSHA: digestOf([]byte(externalBootstrap)), AttemptSHA: digestOf(staged),
	}}
	s := collectorStatus{Running: true, collectorRegistration: f.stored}
	interrupted := func(next collectorRegistration) error {
		f.stored = next
		return logexport.ErrStorage
	}
	result := applyRevision(t.Context(), f, s, cfg, nil, interrupted)
	require.NotEmpty(t, result.Problem)
	require.Equal(t, digestOf(staged), f.stored.ExternalStagedSHA)
	require.NotEqual(t, digestOf(staged), f.stored.AttemptSHA)
	require.Zero(t, f.signals)
	s.collectorRegistration = f.stored
	f.file = []byte("operator edit")
	refused := applyRevision(t.Context(), f, s, cfg, nil, f.save)
	require.Contains(t, refused.Problem, "changed")
	require.Zero(t, f.signals)
	require.Equal(t, "operator edit", string(f.file))
	f.file = staged
	s.collectorRegistration = f.stored
	got := applyRevision(t.Context(), f, s, cfg, nil, f.save)
	require.Empty(t, got.Problem)
	require.True(t, externalIdle(got))
	require.Empty(t, got.ExternalStagedSHA)
	require.Equal(t, 1, f.signals)
}
