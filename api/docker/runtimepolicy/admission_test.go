package runtimepolicy

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type engine struct {
	info    system.Info
	items   []container.Summary
	listErr error
}

func (d *engine) Info(context.Context) (system.Info, error) { return d.info, nil }
func (d *engine) ContainerList(_ context.Context, opts container.ListOptions) ([]container.Summary, error) {
	if !opts.All || !opts.Filters.Match("label", Label) {
		return nil, errors.New("expected all managed containers including stopped")
	}
	return append([]container.Summary(nil), d.items...), d.listErr
}

func host(t *testing.T) *engine {
	return &engine{info: system.Info{
		ID: t.Name(), OSType: "linux", NCPU: 4, MemTotal: 10000 * mib, MemoryLimit: true, SwapLimit: true,
		CPUCfsPeriod: true, CPUCfsQuota: true, LoggingDriver: "json-file", Driver: "overlay2",
		DriverStatus: [][2]string{{"Backing Filesystem", "xfs"}},
	}}
}

func enabled() portainer.RuntimeResourcePolicy {
	p := portainer.DefaultRuntimeResourcePolicy()
	p.Enabled = true
	return p
}

func acquire(t *testing.T, d *engine, p portainer.RuntimeResourcePolicy) *Admission {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	a, err := Begin(ctx, d, p)
	require.NoError(t, err)
	require.NotNil(t, a)
	t.Cleanup(a.Close)
	return a
}

func TestUnconfiguredAndUnsupported(t *testing.T) {
	a, err := Begin(t.Context(), nil, portainer.RuntimeResourcePolicy{})
	require.NoError(t, err)
	require.Nil(t, a)
	d := host(t)
	d.info.Swarm.LocalNodeState = "active"
	a, err = Begin(t.Context(), d, enabled())
	require.NoError(t, err)
	require.Nil(t, a)
	d.info.Swarm.LocalNodeState = "inactive"
	d.info.CPUCfsQuota = false
	_, err = Begin(t.Context(), d, enabled())
	require.ErrorContains(t, err, "CPU quotas")
	d.info.CPUCfsQuota = true
	d.info.DriverStatus = nil
	p := enabled()
	p.DiskLimitMiB = 100
	_, err = Begin(t.Context(), d, p)
	require.ErrorContains(t, err, "writable layer")
	d.listErr = errors.New("offline")
	_, err = Begin(t.Context(), d, enabled())
	require.ErrorContains(t, err, "offline")
	d.listErr = nil
	acquire(t, d, enabled()).Close()
}

func TestRuntimeLimits(t *testing.T) {
	p := enabled()
	p.DiskLimitMiB = 256
	p.LogSizeMiB = 5
	d := host(t)
	a := acquire(t, d, p)
	h := &container.HostConfig{}
	labels := map[string]string{"app": "a"}
	require.NoError(t, a.Apply(h, labels, 1))
	require.Equal(t, int64(800000000), h.NanoCPUs)
	require.Equal(t, int64(1000*mib), h.Memory)
	require.Equal(t, h.Memory, h.MemorySwap)
	require.Equal(t, "268435456", h.StorageOpt["size"])
	require.Equal(t, "json-file", h.LogConfig.Type)
	require.Equal(t, map[string]string{"max-size": "5242880", "max-file": "3"}, h.LogConfig.Config)
	require.Equal(t, "a", labels["app"])
	v, err := parseAllocation(labels[Label])
	require.NoError(t, err)
	require.Equal(t, allocation{800000000, 1000 * mib, 256 * mib}, v)

	h = &container.HostConfig{
		Resources:  container.Resources{CPUQuota: 30000, CPUPeriod: 100000, Memory: 256 * mib},
		LogConfig:  container.LogConfig{Type: "local", Config: map[string]string{"max-size": "1m", "max-file": "2", "compress": "true"}},
		StorageOpt: map[string]string{"size": "100M", "other": "keep"},
	}
	require.NoError(t, a.Apply(h, labels, 1))
	require.Zero(t, h.NanoCPUs)
	require.Equal(t, int64(30000), h.CPUQuota)
	require.Equal(t, int64(256*mib), h.Memory)
	require.Equal(t, map[string]string{"size": "104857600", "other": "keep"}, h.StorageOpt)
	require.Equal(t, map[string]string{"max-size": "1000000", "max-file": "2", "compress": "true"}, h.LogConfig.Config)
	h = &container.HostConfig{Resources: container.Resources{CPUQuota: 100000, Memory: 2000 * mib}, LogConfig: container.LogConfig{Type: "syslog"}}
	require.NoError(t, a.Apply(h, labels, 1))
	require.Equal(t, int64(80000), h.CPUQuota)
	require.Equal(t, int64(1000*mib), h.Memory)
	require.Empty(t, h.LogConfig.Config)
}

func TestRejectInconsistentLimits(t *testing.T) {
	p := enabled()
	p.DiskLimitMiB = 128
	p.LogSizeMiB = 5
	for _, h := range []container.HostConfig{
		{Resources: container.Resources{MemoryReservation: 1001 * mib}},
		{Resources: container.Resources{Memory: 1}},
		{Resources: container.Resources{CPUQuota: 50000, NanoCPUs: 500000000}},
		{Resources: container.Resources{CPUPeriod: 1000}},
		{StorageOpt: map[string]string{"size": "invalid"}},
		{LogConfig: container.LogConfig{Config: map[string]string{"max-file": "no"}}},
	} {
		a := acquire(t, host(t), p)
		labels := make(map[string]string)
		require.Error(t, a.Apply(&h, labels, 1))
		require.Empty(t, labels)
		a.Close()
	}
}

func TestSharedBudget(t *testing.T) {
	for _, resource := range []string{"CPU", "memory", "writable layer"} {
		t.Run(resource, func(t *testing.T) {
			d := host(t)
			p := enabled()
			switch resource {
			case "CPU":
				p.HostCPUPercent = p.CPUPercent * 2
			case "memory":
				p.HostMemoryPercent = p.MemoryPercent * 2
			case "writable layer":
				p.DiskLimitMiB = 500
				p.HostDiskMiB = 1000
			}
			a := acquire(t, d, p)
			labels := make(map[string]string)
			require.NoError(t, a.Apply(&container.HostConfig{}, labels, 1))
			a.Close()
			d.items = []container.Summary{{ID: "old", State: "exited", Labels: labels}}
			b := acquire(t, d, p)
			require.ErrorContains(t, b.Apply(&container.HostConfig{}, make(map[string]string), 2), resource)
			b.Close()
			c := acquire(t, d, p)
			c.ReplaceContainer("old")
			require.NoError(t, c.Apply(&container.HostConfig{}, make(map[string]string), 2))
			require.ErrorContains(t, c.Apply(&container.HostConfig{}, make(map[string]string), math.MaxInt), "CPU")
		})
	}
}

func TestDaemonGateAndReconcile(t *testing.T) {
	d := host(t)
	p := enabled()
	a := acquire(t, d, p)
	// A second connection to the same daemon waits, others proceed independently.
	other := *d
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Begin(ctx, &other, p)
	require.ErrorIs(t, err, context.Canceled)
	other.info.ID += "-different"
	acquire(t, &other, p).Close()
	a.Close()
	for _, oneOff := range []string{"False", "True"} {
		d.items = append(d.items, container.Summary{Labels: map[string]string{Label: "800000000:1048576000:0",
			"com.docker.compose.config-hash": "hash", "com.docker.compose.project": "app", "com.docker.compose.service": "web", "com.docker.compose.oneoff": oneOff}})
	}
	b := acquire(t, d, p)
	b.ReplaceService("app", "web")
	require.NoError(t, b.Apply(&container.HostConfig{}, make(map[string]string), 3))
	require.ErrorContains(t, b.Apply(&container.HostConfig{}, make(map[string]string), 1), "CPU")
	b.Close()
	d.items[0].Labels[Label] = "invalid"
	c := acquire(t, d, p)
	require.ErrorContains(t, c.Apply(&container.HostConfig{}, map[string]string{}, 1), "allocation")
}

func TestUpdateStaysWithinReservation(t *testing.T) {
	cur := container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 256 * mib, MemorySwap: 256 * mib}}},
		Config:            &container.Config{Labels: map[string]string{Label: "800000000:268435456:0"}},
	}
	for _, u := range []container.Resources{{Memory: 400 * mib}, {CPUQuota: -1}, {CPUPeriod: 100000, CPUQuota: 85000}, {NanoCPUs: 900000000}} {
		require.Error(t, CheckUpdate(cur, &u))
	}
	u := container.Resources{Memory: 128 * mib, MemorySwap: -1, NanoCPUs: 500000000}
	require.NoError(t, CheckUpdate(cur, &u))
	require.Equal(t, u.Memory, u.MemorySwap)
	cur.Config.Labels = nil
	require.NoError(t, CheckUpdate(cur, &container.Resources{Memory: 500 * mib}))
}

// Every goroutine acts as a client of the same engine. The engine returns
// the latest container list when called inside the admission gate.
func TestConcurrentCreatesShareOneHostBudget(t *testing.T) {
	d := host(t)
	p := enabled()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const requests = 16
	start := make(chan struct{})
	results := make(chan error, requests)
	for i := 0; i < requests; i++ {
		go func() {
			<-start
			a, err := Begin(ctx, d, p)
			if err == nil {
				labels := make(map[string]string)
				err = a.Apply(&container.HostConfig{}, labels, 1)
				if err == nil {
					d.items = append(d.items, container.Summary{Labels: labels})
				}
				a.Close()
			}
			results <- err
		}()
	}
	close(start)
	for i := 0; i < requests; i++ {
		if err := <-results; err != nil {
			assert.ErrorContains(t, err, "CPU budget exceeded")
		}
	}
	require.Len(t, d.items, 4)
}
