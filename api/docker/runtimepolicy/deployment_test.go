package runtimepolicy

import (
	"math"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/stretchr/testify/require"
)

func servingReplica(id string, memoryMiB int64) container.Summary {
	return container.Summary{ID: id, Names: []string{"/" + id}, State: "running", Labels: map[string]string{
		Label:                        allocation{cpu: 800000000, memory: memoryMiB * mib}.String(),
		"com.docker.compose.project": "lab", "com.docker.compose.service": "api", "com.docker.compose.config-hash": "same",
	}}
}

func replace(t *testing.T, d *engine, p portainer.RuntimeResourcePolicy) *Admission {
	t.Helper()
	a, err := BeginReplacement(t.Context(), d, p)
	require.NoError(t, err)
	require.NotNil(t, a)
	t.Cleanup(a.Close)
	return a
}

func TestDeploymentOnlyChargesRunningReplicaGrowth(t *testing.T) {
	d, p := enforcing(t)
	d.info.MemTotal = 8000 * mib
	policy := enabled()
	policy.MemoryPercent = 25
	d.items = []container.Summary{servingReplica("one", 2000), servingReplica("two", 2000)}
	SetGate(d.info.ID, p, time.Now(), "normal", 4500)
	up := replace(t, d, policy)
	up.ReplaceService("lab", "api")
	require.NoError(t, up.ApplyTo(&container.HostConfig{}, map[string]string{}, 2, "", "lab", "api"))
	require.Zero(t, up.requested)
	require.EqualValues(t, 2900*mib, up.freeBytes)
	require.NoError(t, up.ReserveDeployment())
	up.Commit()
	up.Close()
	require.Zero(t, PendingMemory(d.info.ID, time.Now().Add(-time.Second)))

	// The third replica is new. Credit is restricted to its own running
	// predecessors, even when another service has been pruned.
	third := replace(t, d, policy)
	third.ReplaceService("lab", "api")
	require.NoError(t, third.ApplyTo(&container.HostConfig{}, map[string]string{}, 3, "", "lab", "api"))
	require.EqualValues(t, 2000*mib, third.requested)
	third.Close()
	d.items[0].State = "exited"
	stopped := replace(t, d, policy)
	stopped.ReplaceService("lab", "api")
	require.ErrorContains(t, stopped.ApplyTo(&container.HostConfig{}, map[string]string{}, 3, "", "lab", "api"), "minimum available")
	require.NoError(t, stopped.ApplyTo(&container.HostConfig{}, map[string]string{}, 2, "", "lab", "api"))
	require.EqualValues(t, 2000*mib, stopped.requested)
	stopped.Close()
	d.items[0].State = "running"
	d.items[0].Labels["com.docker.compose.oneoff"] = "True"
	oneOff := replace(t, d, policy)
	oneOff.ReplaceService("lab", "api")
	require.NoError(t, oneOff.ApplyTo(&container.HostConfig{}, map[string]string{}, 2, "", "lab", "api"))
	require.EqualValues(t, 2000*mib, oneOff.requested)
	oneOff.Close()
}

func TestDeploymentReserveUnlocksAndKeepsBudget(t *testing.T) {
	d, p := enforcing(t)
	policy := enabled()
	setAt := time.Now()
	SetGate(d.info.ID, p, setAt, "normal", 4700)
	up := replace(t, d, policy)
	up.ReplaceService("lab", "api")
	labels := map[string]string{}
	require.NoError(t, up.ApplyTo(&container.HostConfig{}, labels, 2, "", "lab", "api"))
	_, ok := TryLockHost(d.info.ID)
	require.False(t, ok)
	require.NoError(t, up.ReserveDeployment())
	release, ok := TryLockHost(d.info.ID)
	require.True(t, ok, "sampler can run during an Up or health wait")
	release()
	cpu, mem := PendingDeployments(d.info.ID)
	require.EqualValues(t, 1600000000, cpu)
	require.EqualValues(t, 2000*mib, mem)
	require.EqualValues(t, 2000*mib, PendingMemory(d.info.ID, setAt))
	other := acquire(t, d, policy)
	require.ErrorContains(t, other.Apply(&container.HostConfig{}, map[string]string{}, 1), "minimum available")
	other.Close()
	_, err := ReserveBuild(t.Context(), d, d.info, policy, nano, 701*mib)
	require.ErrorContains(t, err, "minimum available")
	// A newly measured host has more available memory, but the pending
	// CPU reservation still counts against the aggregate.
	SetGate(d.info.ID, p, time.Now(), "normal", 9000)
	other = acquire(t, d, policy)
	require.ErrorContains(t, other.Apply(&container.HostConfig{}, map[string]string{}, 3), "CPU")
	other.Close()
	dupe := replace(t, d, policy)
	dupe.ReplaceService("lab", "api")
	require.NoError(t, dupe.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "", "lab", "api"))
	require.ErrorContains(t, dupe.ReserveDeployment(), "same workload")
	dupe.Close()
	// Label now visible for one of two replicas. Count the other once.
	d.items = []container.Summary{servingReplica("one", 1000)}
	cpu, mem = PendingDeployments(d.info.ID, d.items)
	require.EqualValues(t, 800000000, cpu)
	require.EqualValues(t, 1000*mib, mem)
	other = acquire(t, d, policy)
	require.NoError(t, other.Apply(&container.HostConfig{}, map[string]string{}, 2))
	other.Close()
	up.Commit()
	up.Close()
	up.Close()
	cpu, mem = PendingDeployments(d.info.ID)
	require.Zero(t, cpu)
	require.Zero(t, mem)
	require.EqualValues(t, 2000*mib, PendingMemory(d.info.ID, setAt), "commit debits the sample only once")
	SetGate(d.info.ID, p, time.Now(), "normal", 9000)
	require.Zero(t, PendingMemory(d.info.ID, time.Now()))
}

func TestRecreateReserveUnlocksAndCancels(t *testing.T) {
	d, p := enforcing(t)
	d.items = []container.Summary{servingReplica("one", 800)}
	SetGate(d.info.ID, p, time.Now(), "normal", 2250)
	a := replace(t, d, enabled())
	a.ReplaceContainer("one")
	require.NoError(t, a.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "/one", "lab", "api"))
	require.EqualValues(t, 200*mib, a.requested)
	require.NoError(t, a.ReserveDeployment())
	release, ok := TryLockHost(d.info.ID)
	require.True(t, ok)
	release()
	cpu, mem := PendingDeployments(d.info.ID, d.items)
	require.Zero(t, cpu)
	require.EqualValues(t, 200*mib, mem)
	d.items = nil
	cpu, mem = PendingDeployments(d.info.ID, d.items)
	require.EqualValues(t, 800000000, cpu)
	require.EqualValues(t, 1000*mib, mem)
	a.Close() // Stop cancelled before creating a replacement.
	require.Zero(t, PendingMemory(d.info.ID, time.Time{}))
	cpu, mem = PendingDeployments(d.info.ID)
	require.Zero(t, cpu)
	require.Zero(t, mem)
}

func TestOverBudgetOnlyAcceptsNonExpandingReplacements(t *testing.T) {
	d, p := enforcing(t)
	d.items = []container.Summary{servingReplica("legacy", 500), servingReplica("db", 500)}
	delete(d.items[0].Labels, Label)
	d.items[1].Labels["com.docker.compose.service"] = "db"
	selected := map[string]Adopted{"legacy": {CPU: 800000000, Memory: 0, Stack: "lab", Service: "api", MaxCPU: 700000000}}
	SetHostGate(d.info.ID, p, time.Now(), "normal", 6000, selected, true)
	delete(selected, "legacy")
	limits, ok := AdoptedLimits(d.info.ID, "legacy")
	require.True(t, ok)
	require.EqualValues(t, 700000000, limits.MaxCPU)
	_, err := Begin(t.Context(), d, enabled())
	require.ErrorContains(t, err, "over budget")
	_, err = ReserveBuild(t.Context(), d, d.info, enabled(), nano, 100*mib)
	require.ErrorContains(t, err, "over budget")
	wrong := replace(t, d, enabled())
	wrong.ReplaceService("lab", "api")
	require.ErrorContains(t, wrong.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "", "lab", "other"), "over budget")
	require.ErrorContains(t, wrong.ApplyTo(&container.HostConfig{}, map[string]string{}, 2, "", "lab", "api"), "over budget")
	wrong.Close()
	db := replace(t, d, enabled())
	db.ReplaceContainer("db")
	require.ErrorContains(t, db.Apply(&container.HostConfig{}, map[string]string{}, 1), "must not increase")
	require.NoError(t, db.Apply(&container.HostConfig{Resources: container.Resources{Memory: 300 * mib}}, map[string]string{}, 1))
	db.Close()
	legacy := &measuredEngine{engine: d, resources: map[string]container.Resources{"legacy": {NanoCPUs: 800000000}}}
	repaired, err := BeginReplacement(t.Context(), legacy, enabled())
	require.NoError(t, err)
	defer repaired.Close()
	repaired.ReplaceService("lab", "api")
	require.NoError(t, repaired.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "", "lab", "api"))
	require.EqualValues(t, 1000*mib, repaired.requested, "unlimited RAM has no measurable reservation to credit")
	require.NoError(t, repaired.ReserveDeployment())
	repaired.Commit()
	repaired.Close()
	SetHostGate(d.info.ID, p, time.Now(), "normal", 2300, map[string]Adopted{"legacy": {CPU: 0, Memory: 0}}, false)
	noSpare := replace(t, d, enabled())
	noSpare.ReplaceContainer("legacy")
	require.ErrorContains(t, noSpare.Apply(&container.HostConfig{}, map[string]string{}, 1), "minimum available")
}

func TestInvalidAllocationNamesWorkloadAndAllowsRepair(t *testing.T) {
	d, p := enforcing(t)
	for _, raw := range []string{"invalid", allocation{cpu: math.MaxInt64, memory: mib}.String(), allocation{cpu: nano, memory: math.MaxInt64}.String()} {
		c := servingReplica("api-1", 100)
		c.Labels[Label] = raw
		d.items = []container.Summary{c}
		_, _, err := ReadAllocation(c, d.info)
		require.ErrorContains(t, err, "api-1")
		SetHostGate(d.info.ID, p, time.Now(), "normal", 6000, nil, true, err.Error())
		_, err = Begin(t.Context(), d, enabled())
		require.ErrorContains(t, err, "api-1")
		a := replace(t, d, enabled())
		a.ReplaceContainer("api-1")
		require.ErrorContains(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1), "verified limits")
		a.Close()
		a = replace(t, d, enabled())
		a.ReplaceContainer("api-1", &container.HostConfig{Resources: container.Resources{NanoCPUs: nano, Memory: 1000 * mib}})
		require.NoError(t, a.Apply(&container.HostConfig{}, map[string]string{}, 1))
		require.EqualValues(t, 1000*mib, a.requested)
		a.Close()
	}
}
