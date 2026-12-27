package runtimepolicy

import (
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func TestReserveReplacementMemoryDuringHandoff(t *testing.T) {
	for _, path := range []string{"recreate", "compose"} {
		t.Run(path, func(t *testing.T) {
			d, p := enforcing(t)
			d.items = []container.Summary{servingReplica("old", 1000)}
			initial := time.Now().Add(-time.Second)
			SetGate(d.info.ID, p, initial, "elevated", 2400)
			up := replace(t, d, enabled())
			if path == "compose" {
				up.ReplaceService("lab", "api")
			} else {
				up.ReplaceContainer("old")
			}
			require.NoError(t, up.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "old", "lab", "api"))
			require.NoError(t, up.ReserveDeployment())
			require.Zero(t, PendingMemory(d.info.ID, initial), "an unchanged running replica is already covered by the original sample")
			d.items[0].State = "exited"
			gap := time.Now()
			require.EqualValues(t, 1000*mib, PendingMemory(d.info.ID, gap), "sampler must reserve memory before publishing the measurement")
			SetGate(d.info.ID, p, gap, "normal", 3400)
			check := func() {
				// 3400 - 2000 host reserve - 1000 replacement leaves 400.
				b := acquire(t, d, enabled())
				require.ErrorContains(t, b.Apply(&container.HostConfig{}, map[string]string{}, 1), "minimum available")
				require.NoError(t, b.Apply(&container.HostConfig{Resources: container.Resources{Memory: 400 * mib}}, map[string]string{}, 1))
				b.Close()
				_, err := ReserveBuild(t.Context(), d, d.info, enabled(), nano, 401*mib)
				require.ErrorContains(t, err, "minimum available")
			}
			check()
			up.Commit()
			up.Close()
			require.EqualValues(t, 1000*mib, PendingMemory(d.info.ID, gap), "transferred to the gate exactly once")
			check()
			d.items = []container.Summary{servingReplica("new", 1000)}
			fresh := time.Now()
			SetGate(d.info.ID, p, fresh, "normal", 2400)
			require.Zero(t, PendingMemory(d.info.ID, fresh))
		})
	}
}

func TestReplacementSamplePublishedAfterClose(t *testing.T) {
	for _, finish := range []string{"committed", "rollback"} {
		t.Run(finish, func(t *testing.T) {
			d, p := enforcing(t)
			d.items = []container.Summary{servingReplica("old", 800)}
			initial := time.Now().Add(-time.Second)
			SetGate(d.info.ID, p, initial, "normal", 2400)
			up := replace(t, d, enabled())
			up.ReplaceContainer("old")
			require.NoError(t, up.Apply(&container.HostConfig{}, map[string]string{}, 1))
			require.NoError(t, up.ReserveDeployment())
			require.EqualValues(t, 200*mib, PendingMemory(d.info.ID, initial))
			gap := time.Now()
			var growth int64
			if finish == "committed" {
				growth = 200 * mib
				up.Commit()
			}
			up.Close()
			require.EqualValues(t, growth, PendingMemory(d.info.ID, initial))
			require.EqualValues(t, 800*mib+growth, PendingMemory(d.info.ID, gap))
			SetGate(d.info.ID, p, gap, "normal", 3200)
			SetGate(d.info.ID, p, gap, "normal", 3200)
			require.EqualValues(t, 800*mib+growth, PendingMemory(d.info.ID, gap))
			b := acquire(t, d, enabled())
			require.ErrorContains(t, b.Apply(&container.HostConfig{}, map[string]string{}, 1), "minimum available")
			b.Close()
			fresh := time.Now()
			SetGate(d.info.ID, p, fresh, "normal", 2400)
			require.Zero(t, PendingMemory(d.info.ID, fresh))
		})
	}
}

func TestRepairInvalidLabelsOneAtATime(t *testing.T) {
	d, p := enforcing(t)
	for _, id := range []string{"db", "web"} {
		old := servingReplica(id, 500)
		old.Labels[Label] = "malformed"
		d.items = append(d.items, old)
	}
	SetHostGate(d.info.ID, p, time.Now(), "normal", 6000, nil, true, "invalid allocation")
	_, err := Begin(t.Context(), d, enabled())
	require.ErrorContains(t, err, "over budget")
	for _, h := range []*container.HostConfig{
		nil,
		{Resources: container.Resources{Memory: 500 * mib}},
		{Resources: container.Resources{NanoCPUs: 500000000}},
	} {
		a := replace(t, d, enabled())
		a.ReplaceContainer("web", h)
		require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "Use Recreate")
		a.Close()
	}
	for _, res := range []container.Resources{
		{NanoCPUs: 500000000, Memory: 500 * mib},
		{CPUQuota: 50000, Memory: 500 * mib},
	} {
		a := replace(t, d, enabled())
		current := &container.HostConfig{Resources: res}
		a.ReplaceContainer("web", current)
		current.Memory = 800 * mib
		require.ErrorContains(t, a.Apply(current, map[string]string{}, 1), "repair must not increase")
		require.ErrorContains(t, a.Apply(&container.HostConfig{Resources: container.Resources{NanoCPUs: 600000000, Memory: 500 * mib}}, map[string]string{}, 1), "repair must not increase")
		require.ErrorContains(t, a.Apply(&container.HostConfig{Resources: res}, map[string]string{}, 2), "repair must not increase")
		labels := map[string]string{}
		require.NoError(t, a.Apply(&container.HostConfig{Resources: res}, labels, 1))
		require.EqualValues(t, 500*mib, a.requested, "invalid metadata grants no credit")
		require.Equal(t, "500000000:524288000:0", labels[Label])
		require.NoError(t, a.ReserveDeployment())
		a.Close()
	}
	SetHostGate(d.info.ID, p, time.Now(), "normal", 2200, nil, true)
	a := replace(t, d, enabled())
	current := &container.HostConfig{Resources: container.Resources{NanoCPUs: 500000000, Memory: 500 * mib}}
	a.ReplaceContainer("web", current)
	require.ErrorContains(t, a.Apply(current, map[string]string{}, 1), "minimum available")
	a.Close()
	d.items[1].State = "exited"
	a = replace(t, d, enabled())
	a.ReplaceContainer("web", current)
	require.ErrorContains(t, a.Apply(current, map[string]string{}, 1), "Use Recreate")
}

func TestGlobalBudgetAndExitedServicesRequireCapacity(t *testing.T) {
	d := host(t)
	policy := enabled()
	policy.HostCPUPercent = 50
	for _, id := range []string{"a", "b", "c", "d"} {
		d.items = append(d.items, servingReplica(id, 500))
	}
	a := replace(t, d, policy)
	a.ReplaceContainer("a")
	h := &container.HostConfig{Resources: container.Resources{NanoCPUs: 400000000, Memory: 500 * mib}}
	require.ErrorContains(t, a.Apply(h, map[string]string{}, 1), "global limits in Settings still apply")
	a.Close()
	d.items = d.items[:3]
	a = replace(t, d, policy)
	a.ReplaceContainer("a")
	require.NoError(t, a.Apply(h, map[string]string{}, 1))
	a.Close()
	p := DefaultAdaptivePolicy()
	p.Mode = "static"
	t.Cleanup(func() { RemoveGate(d.info.ID) })
	d.items[0].State = "exited"
	d.items[0].Labels["com.docker.compose.service"] = "init"
	SetHostGate(d.info.ID, p, time.Now(), "normal", 8000, nil, true)
	a = replace(t, d, policy)
	a.ReplaceService("lab", "init")
	require.ErrorContains(t, a.ApplyTo(h, map[string]string{}, 1, "a", "lab", "init"), "Starting an exited service requires free capacity")
	a.Close()
	SetHostGate(d.info.ID, p, time.Now(), "normal", 8000, nil, false)
	a = replace(t, d, policy)
	a.ReplaceService("lab", "init")
	require.NoError(t, a.ApplyTo(h, map[string]string{}, 1, "a", "lab", "init"))
	require.EqualValues(t, 500*mib, a.requested)
}

func TestRollbackProtectsLargerPredecessor(t *testing.T) {
	d, p := enforcing(t)
	d.items = []container.Summary{servingReplica("old", 1500)}
	initial := time.Now().Add(-time.Second)
	SetGate(d.info.ID, p, initial, "normal", 2400)
	up := replace(t, d, enabled())
	up.ReplaceContainer("old")
	require.NoError(t, up.Apply(&container.HostConfig{}, map[string]string{}, 1))
	require.NoError(t, up.ReserveDeployment())
	require.Zero(t, PendingMemory(d.info.ID, initial))
	gap := time.Now()
	SetGate(d.info.ID, p, gap, "normal", 3900)
	require.EqualValues(t, 1500*mib, PendingMemory(d.info.ID, gap))
	up.Close() // Creation failed and Docker restarted the previous container.
	b := acquire(t, d, enabled())
	require.ErrorContains(t, b.Apply(&container.HostConfig{Resources: container.Resources{Memory: 401 * mib}}, map[string]string{}, 1), "minimum available")
}

func TestSnapshotAccountsForCompletionDuringDockerList(t *testing.T) {
	d, _ := enforcing(t)
	up := replace(t, d, enabled())
	up.ReplaceService("lab", "api")
	require.NoError(t, up.ApplyTo(&container.HostConfig{}, map[string]string{}, 2, "", "lab", "api"))
	require.NoError(t, up.ReserveDeployment())
	release, ok := TryLockHost(d.info.ID)
	require.True(t, ok)
	defer release()
	snapshot := SnapshotDeployments(d.info.ID)
	up.Commit()
	up.Close()
	cpu, memory := snapshot.Pending([]container.Summary{servingReplica("one", 1000)})
	require.EqualValues(t, 800000000, cpu)
	require.EqualValues(t, 1000*mib, memory)
	cpu, memory = SnapshotDeployments(d.info.ID).Pending(nil)
	require.Zero(t, cpu)
	require.Zero(t, memory)
}

func TestReplacementRechecksNewAllocationProblem(t *testing.T) {
	d, p := enforcing(t)
	d.items = []container.Summary{servingReplica("old", 1000)}
	a := replace(t, d, enabled())
	a.ReplaceContainer("old")
	require.NoError(t, a.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "old", "lab", "api"))
	require.NoError(t, a.ReserveDeployment())
	require.NoError(t, a.VerifyBeforeStop(""))
	SetHostGate(d.info.ID, p, time.Now(), "normal", 9000, nil, true, "managed allocation drift")
	require.ErrorContains(t, a.VerifyStopReady(), "allocation verification")
	require.ErrorContains(t, a.VerifyReplacement(), "allocation verification")
}
