package runtimepolicy

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/stretchr/testify/require"
)

func TestOverridesOnlyTightenManagedHosts(t *testing.T) {
	d, p := enforcing(t)
	original, err := json.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(original), "overrides")
	b := portainer.DefaultComposeBuildPolicy()
	b.MaxConcurrentBuilds = 4
	b.MemoryBasis = portainer.ComposeBuildMemoryBasisAvailable
	b.MemoryPercent = 75
	b.AllowHostNetwork = true
	b.AutoConfigureBuilderCgroup = true
	b.UseLegacyBuild = true
	p.Overrides = Overrides{CPUPercent: 12, MemoryPercent: 5, BuildCPUPercent: 25, BuildMemoryPercent: 65, MaxConcurrentBuilds: 2}
	for _, mode := range []string{"inherit", "observe", "static", "hybrid"} {
		p.Mode = mode
		SetGate(d.info.ID, p, time.Now(), "normal", 9000)
		actual := EffectiveBuildPolicy(b, p)
		a := acquire(t, d, enabled())
		config := &container.HostConfig{}
		require.NoError(t, a.ApplyTo(config, map[string]string{}, 1, "/test", "", ""))
		a.Close()
		if mode == "inherit" || mode == "observe" {
			require.Equal(t, b, actual)
			require.EqualValues(t, 1000*mib, config.Memory)
			continue
		}
		require.EqualValues(t, 480000000, config.NanoCPUs)
		require.EqualValues(t, 500*mib, config.Memory)
		want := b
		want.CPUPercent, want.MemoryPercent, want.MaxConcurrentBuilds = 25, 65, 2
		require.Equal(t, want, actual)
	}
	b.MemoryBasis = portainer.ComposeBuildMemoryBasisTotal
	b.MemoryPercent = 40
	s := &portainer.Settings{ComposeBuildPolicy: &b}
	require.ErrorContains(t, p.Overrides.Conflict(Overrides{}, s), "build memory")
	require.NoError(t, p.Overrides.Conflict(p.Overrides, s))
	require.Equal(t, 40, EffectiveBuildPolicy(b, p).MemoryPercent)
	for _, o := range []Overrides{{CPUPercent: -1}, {MemoryPercent: 101}, {BuildMemoryPercent: 91}, {BuildCPUPercent: 51}, {MaxConcurrentBuilds: 9}, {MaxConcurrentDeployments: 9}, {DeploymentCooldownSeconds: 3601}} {
		p.Overrides = o
		require.Error(t, p.Validate())
	}
	for _, o := range []Overrides{{CPUPercent: 21}, {MemoryPercent: 11}, {BuildMemoryPercent: 50}, {MaxConcurrentBuilds: 5}, {MaxConcurrentDeployments: 2}, {DeploymentCooldownSeconds: 29}} {
		require.Error(t, o.Conflict(Overrides{}, s))
	}
}

func TestComposeSlotsShareDaemonAcrossPullAndUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, p := enforcing(t)
		agent := *local
		other := *local
		other.info.ID += "-other"
		// synctest restarts its clock for each run, including -count.
		defer func() {
			slots.Lock()
			defer slots.Unlock()
			delete(slots.byDaemon, local.info.ID)
			delete(slots.byDaemon, other.info.ID)
		}()
		config := portainer.DeploymentPolicy{Enabled: true, MaxConcurrentDeployments: 2, CooldownSeconds: 5}
		p.Overrides = Overrides{MaxConcurrentDeployments: 1, DeploymentCooldownSeconds: 30}
		SetGate(local.info.ID, p, time.Now(), "normal", 8000)
		a, finish := WithComposeDeployment(t.Context(), config)
		defer finish()
		b, done := WithComposeDeployment(t.Context(), config)
		defer done()
		require.NoError(t, AdmitComposePhase(a, local))
		require.NoError(t, AdmitComposePhase(a, &agent))
		require.ErrorContains(t, AdmitComposePhase(a, &other), "changed")
		require.ErrorContains(t, AdmitComposePhase(b, &agent), "concurrent")
		independent, end := WithComposeDeployment(t.Context(), config)
		require.NoError(t, AdmitComposePhase(independent, &other))
		end()
		finish()
		finish()
		require.ErrorContains(t, AdmitComposePhase(b, &agent), "30 seconds")
		time.Sleep(30 * time.Second)
		require.NoError(t, AdmitComposePhase(b, &agent))
		require.ErrorContains(t, AdmitComposePhase(a, local), "finished")
	})
}

func TestComposeSlotsFailClosedAndObserveOnly(t *testing.T) {
	d, p := enforcing(t)
	config := portainer.DefaultDeploymentPolicy()
	ctx, finish := WithComposeDeployment(t.Context(), config)
	require.NoError(t, AdmitComposePhase(ctx, nil))
	finish()
	config.Enabled = true
	config.MaxConcurrentDeployments = 2
	config.CooldownSeconds = 0
	a, closeA := WithComposeDeployment(t.Context(), config)
	defer closeA()
	b, closeB := WithComposeDeployment(t.Context(), config)
	defer closeB()
	canceled, cancel := context.WithCancel(a)
	cancel()
	require.ErrorIs(t, AdmitComposePhase(canceled, d), context.Canceled)
	p.Overrides = Overrides{MaxConcurrentDeployments: 1}
	SetGate(d.info.ID, p, time.Now().Add(-time.Hour), "normal", 8000)
	require.ErrorContains(t, AdmitComposePhase(a, d), "stale")
	SetGate(d.info.ID, p, time.Now(), "critical", 8000)
	require.ErrorContains(t, AdmitComposePhase(a, d), "critical")
	p.Mode = "observe"
	SetGate(d.info.ID, p, time.Now(), "critical", 0)
	require.NoError(t, AdmitComposePhase(a, d))
	require.NoError(t, AdmitComposePhase(b, d))
	p.Mode = "static"
	SetGate(d.info.ID, p, time.Now(), "normal", 8000)
	require.NoError(t, AdmitComposePhase(b, d))
	c, closeC := WithComposeDeployment(t.Context(), config)
	defer closeC()
	require.ErrorContains(t, AdmitComposePhase(c, d), "concurrent")
}
