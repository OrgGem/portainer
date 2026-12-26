package runtimepolicy

import (
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func manualWorker() container.InspectResponse {
	r := container.Resources{NanoCPUs: nano / 4, Memory: 128 * mib, MemorySwap: 128 * mib}
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{ID: "worker", Name: "/worker", HostConfig: &container.HostConfig{Resources: r}},
		Config:            &container.Config{Labels: servingReplica("worker", 512).Labels},
	}
}

func TestManualGrowthRequiresHealthyHost(t *testing.T) {
	d, p := enforcing(t)
	now := time.Now()
	cur := manualWorker()
	for _, tc := range []struct {
		pressure  string
		at        time.Time
		available int64
		over      bool
	}{
		{"critical", now, 128, false},
		{"high", now, 5000, false},
		{"elevated", now, 5000, false},
		{"unavailable", time.Time{}, 0, false},
		{"normal", now.Add(-5 * time.Minute), 5000, false},
		{"normal", now.Add(-50 * time.Second), 5000, false},
		{"normal", now, 1100, false},
		{"normal", now, 5000, true},
	} {
		SetHostGate(d.info.ID, p, tc.at, tc.pressure, tc.available, nil, tc.over)
		for _, change := range []container.Resources{{Memory: 512 * mib}, {NanoCPUs: nano / 2, Memory: 512 * mib}} {
			limited, err := CheckHostUpdate(d.info.ID, cur, &change)
			require.True(t, limited)
			require.Error(t, err, "%+v", tc)
		}
		// Soft reservations and reductions do not increase either hard limit.
		for _, change := range []container.Resources{{MemoryReservation: 64 * mib}, {Memory: 128 * mib, NanoCPUs: nano / 4}, {NanoCPUs: nano / 5, Memory: 64 * mib}} {
			limited, err := CheckHostUpdate(d.info.ID, cur, &change)
			require.True(t, limited)
			require.NoError(t, err)
		}
	}
	for _, mode := range []string{"static", "hybrid"} {
		p.Mode = mode
		SetGate(d.info.ID, p, now, "critical", 5000)
		_, err := CheckHostUpdate(d.info.ID, cur, &container.Resources{NanoCPUs: nano / 2})
		require.ErrorContains(t, err, "critical")
	}
	p.Mode = "observe"
	SetGate(d.info.ID, p, now, "critical", 128)
	limited, err := CheckHostUpdate(d.info.ID, cur, &container.Resources{NanoCPUs: nano / 2, Memory: 512 * mib})
	require.True(t, limited)
	require.NoError(t, err)
	_, err = CheckHostUpdate(d.info.ID, cur, &container.Resources{Memory: 513 * mib})
	require.Error(t, err, "Observe Only must preserve immutable allocations")
}

func TestManualQuotaGrowthUsesEffectiveRatio(t *testing.T) {
	d, p := enforcing(t)
	SetGate(d.info.ID, p, time.Now(), "critical", 5000)
	cur := manualWorker()
	cur.HostConfig.Resources = container.Resources{CPUQuota: 25000}
	for _, change := range []container.Resources{{CPUPeriod: 50000}, {CPUQuota: 25001}, {CPUQuota: 50001, CPUPeriod: 200000}, {NanoCPUs: nano / 2}} {
		_, err := CheckHostUpdate(d.info.ID, cur, &change)
		require.ErrorContains(t, err, "critical")
	}
	for _, change := range []container.Resources{{CPUPeriod: 150000}, {CPUQuota: 24999}, {CPUQuota: 50000, CPUPeriod: 200000}} {
		_, err := CheckHostUpdate(d.info.ID, cur, &change)
		require.NoError(t, err)
	}
	// The two ratios round up to the same nanocore, but the request is larger.
	cur.HostConfig.Resources = container.Resources{CPUQuota: 1000, CPUPeriod: 999001}
	_, err := CheckHostUpdate(d.info.ID, cur, &container.Resources{CPUQuota: 1001, CPUPeriod: 1000000})
	require.ErrorContains(t, err, "critical")
	cur.Config.Labels = nil
	SetHostGate(d.info.ID, p, time.Now(), "normal", 5000, map[string]Adopted{"worker": {CPU: 1001000, Memory: 128 * mib}}, false)
	_, err = CheckHostUpdate(d.info.ID, cur, &container.Resources{CPUQuota: 1001, CPUPeriod: 1000000})
	require.ErrorContains(t, err, "adopted allocation")
}

func TestManualGrowthHonorsRuleAndCapacity(t *testing.T) {
	d, p := enforcing(t)
	p.Rules = []Rule{{Scope: "service", Target: "lab/api", Priority: "normal", MaxCPUPercent: 10, MaxMemoryPercent: 3}}
	SetGate(d.info.ID, p, time.Now(), "normal", 4000)
	cur := manualWorker()
	check := func(change container.Resources) error {
		hold, err := BeginUpdate(t.Context(), d.info.ID)
		require.NoError(t, err)
		defer hold.Close()
		limited, err := hold.CheckManualUpdate(d.info, enabled(), cur, &change)
		require.True(t, limited)
		return err
	}
	// Rule ceilings are 0.4 CPU and 300 MiB, below the existing label.
	for _, change := range []container.Resources{{NanoCPUs: 400000001}, {CPUQuota: 40001, CPUPeriod: 100000}, {Memory: 300*mib + 1}} {
		require.ErrorContains(t, check(change), "current container resource policy")
	}
	require.NoError(t, check(container.Resources{NanoCPUs: 400000000, Memory: 300 * mib}))
	// A lower rule does not force the other resource down on an independent edit.
	cur.HostConfig.NanoCPUs = nano / 2
	require.NoError(t, check(container.Resources{NanoCPUs: 490000000, Memory: 300 * mib}))
	require.NoError(t, check(container.Resources{Memory: 300 * mib}))
	SetGate(d.info.ID, p, time.Now(), "normal", 2100)
	require.ErrorContains(t, check(container.Resources{Memory: 229 * mib}), "minimum available", "20 percent reserve is above the 1024 MiB floor")
	require.NoError(t, check(container.Resources{Memory: 228 * mib}))
	require.Zero(t, PendingMemory(d.info.ID, time.Now()), "rejected or uncommitted updates do not spend a sample")
}

func TestManualGrowthDuringDeployAndBuild(t *testing.T) {
	d, p := enforcing(t)
	at := time.Now()
	SetGate(d.info.ID, p, at, "normal", 2600)
	cur := manualWorker()
	check := func(change container.Resources) error {
		hold, err := BeginUpdate(t.Context(), d.info.ID)
		require.NoError(t, err)
		defer hold.Close()
		_, err = hold.CheckManualUpdate(d.info, enabled(), cur, &change)
		return err
	}
	release, err := ReserveBuild(t.Context(), d, d.info, enabled(), nano/4, 200*mib)
	require.NoError(t, err)
	defer release()
	deploy := replace(t, d, enabled())
	defer deploy.Close()
	deploy.ReplaceService("lab", "api")
	require.NoError(t, deploy.ApplyTo(&container.HostConfig{Resources: container.Resources{Memory: 200 * mib}}, map[string]string{}, 1, "", "lab", "api"))
	require.NoError(t, deploy.ReserveDeployment())
	require.ErrorContains(t, check(container.Resources{NanoCPUs: nano / 2}), "deployment in progress")
	require.NoError(t, check(container.Resources{Memory: 100 * mib}))
	cur.Config.Labels["com.docker.compose.service"] = "other"
	require.ErrorContains(t, check(container.Resources{Memory: 329 * mib}), "minimum available")
	require.NoError(t, check(container.Resources{Memory: 328 * mib}))
}
