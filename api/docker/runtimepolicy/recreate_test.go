package runtimepolicy

import (
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

// The host has 3.2 CPUs available to applications. Only the predecessor's
// allocation is unlabelled. Its replacement gets a 5% rule (0.2 CPU).
func recreateAdoption(t *testing.T, d *engine, id string, source container.Resources) (*Admission, container.Summary) {
	t.Helper()
	policy := enabled()
	policy.CPUPercent = 75
	a := replace(t, d, policy)
	h := &container.HostConfig{Resources: source}
	a.ReplaceContainer(id, h)
	result := container.Summary{ID: id + "-new", Labels: map[string]string{}, State: "running", Names: []string{"/" + id}}
	require.NoError(t, a.ApplyTo(h, result.Labels, 1, id, "", ""))
	cpu, _, ok := Allocation(result.Labels)
	require.True(t, ok)
	require.EqualValues(t, nano/5, cpu)
	require.NoError(t, a.ReserveDeployment())
	return a, result
}

func setRecreateAdoption(t *testing.T) (*engine, AdaptivePolicy, Adopted) {
	t.Helper()
	d, p := enforcing(t)
	p.Rules = []Rule{{Scope: "container", Target: "worker", Priority: "normal", MaxCPUPercent: 5, Adopt: true}}
	old := Adopted{CPU: 3 * nano, MaxCPU: nano / 5, Memory: 512 * mib, MaxMemory: 512 * mib}
	d.items = []container.Summary{{ID: "worker", Names: []string{"/worker"}, State: "running"}}
	SetHostGate(d.info.ID, p, time.Now(), "normal", 9000, map[string]Adopted{"worker": old}, false)
	return d, p, old
}

func checkRecreateCapacity(t *testing.T, d *engine, expectedCPU int64) {
	t.Helper()
	a := acquire(t, d, enabled())
	defer a.Close()
	require.NoError(t, a.chargeExisting())
	require.Equal(t, expectedCPU, a.remaining.cpu)
}

func TestAdoptedRecreateKeepsCPUUntilPostRollbackMeasurement(t *testing.T) {
	for _, outcome := range []string{"create-failed", "start-failed", "late-sample", "observe"} {
		t.Run(outcome, func(t *testing.T) {
			d, p, old := setRecreateAdoption(t)
			const spare = nano / 5
			original := container.Resources{NanoCPUs: old.CPU, Memory: old.Memory}
			up, newItem := recreateAdoption(t, d, "worker", original)
			checkRecreateCapacity(t, d, spare)
			snapshot := SnapshotDeployments(d.info.ID)
			cpu, memory := snapshot.PendingWithAdoptions(d.items, map[string]Adopted{"worker": old})
			require.Zero(t, cpu)
			require.Zero(t, memory)
			// A newer observation can see only a stopped, renamed predecessor.
			d.items[0].State = "exited"
			d.items[0].Names = []string{"/worker-old"}
			gap := time.Now()
			if outcome != "late-sample" {
				SetHostGate(d.info.ID, p, gap, "normal", 9000, nil, false)
			}
			cpu, _ = snapshot.PendingWithAdoptions(d.items, nil)
			require.Equal(t, old.CPU, cpu)
			checkRecreateCapacity(t, d, spare)
			_, err := ReserveBuild(t.Context(), d, d.info, enabled(), spare+1, 128*mib)
			require.ErrorContains(t, err, "CPU")
			if outcome == "start-failed" {
				// Docker committed the new label but the start may still fail.
				up.CommitReplacement(newItem.ID)
				d.items = append(d.items, newItem)
				checkRecreateCapacity(t, d, spare)
				d.items = d.items[:1]
			}
			if outcome == "observe" {
				observe := p
				observe.Mode = "observe"
				SetGate(d.info.ID, observe, time.Time{}, "unavailable", 0)
			}
			d.items[0].State = "running"
			d.items[0].Names = []string{"/worker"}
			up.Close()
			up.Close()
			if outcome == "observe" {
				_, ok := AdoptedLimits(d.info.ID, "worker")
				require.False(t, ok, "observe must not create an admission gate")
			} else {
				checkRecreateCapacity(t, d, spare)
			}
			// An inventory captured before Close must retain its original plan.
			cpu, _ = snapshot.Pending(nil)
			require.Equal(t, old.CPU, cpu)
			SetHostGate(d.info.ID, p, gap, "normal", 9000, nil, false)
			checkRecreateCapacity(t, d, spare)
			held, found := AdoptedLimits(d.info.ID, "worker")
			require.True(t, found)
			require.Equal(t, old, held)
			// A new confirmed inspection can replace the held value.
			updated := old
			updated.CPU = nano
			SetHostGate(d.info.ID, p, time.Now(), "normal", 9000, map[string]Adopted{"worker": updated}, false)
			checkRecreateCapacity(t, d, 2*nano+spare)
		})
	}
}

func TestAdoptedRecreateDropsOnlyConfirmedRemovedSource(t *testing.T) {
	d, p, old := setRecreateAdoption(t)
	up, newItem := recreateAdoption(t, d, "worker", container.Resources{NanoCPUs: old.CPU, Memory: old.Memory})
	beforeClose := time.Now()
	d.items = []container.Summary{newItem}
	// A second create taking the old name cannot cancel its reservation.
	snapshot := SnapshotDeployments(d.info.ID)
	checkRecreateCapacity(t, d, 0)
	up.CommitReplacement(newItem.ID)
	held, _ := snapshot.Pending(d.items)
	require.Equal(t, old.CPU, held, "already-started inventory retained its original plan")
	checkRecreateCapacity(t, d, nano/5)
	up.CompleteReplacement()
	up.Close()
	checkRecreateCapacity(t, d, 3*nano)
	SetHostGate(d.info.ID, p, beforeClose, "normal", 9000, map[string]Adopted{"worker": old}, false)
	checkRecreateCapacity(t, d, 3*nano)
	_, found := AdoptedLimits(d.info.ID, "worker")
	require.False(t, found)
}

func TestRecreateReservesLargerInspectedCPU(t *testing.T) {
	d, p, old := setRecreateAdoption(t)
	old.CPU = nano
	SetHostGate(d.info.ID, p, time.Now(), "normal", 9000, map[string]Adopted{"worker": old}, false)
	up, _ := recreateAdoption(t, d, "worker", container.Resources{CPUQuota: 150000, CPUPeriod: 50000, Memory: old.Memory})
	checkRecreateCapacity(t, d, nano/5)
	up.Close()
	checkRecreateCapacity(t, d, nano/5)
}

func TestConcurrentRecreateOutcomesArePerContainer(t *testing.T) {
	d, p, old := setRecreateAdoption(t)
	old.CPU = nano * 3 / 2
	p.Rules = append(p.Rules, Rule{Scope: "container", Target: "job", Priority: "normal", MaxCPUPercent: 5, Adopt: true})
	d.items = append(d.items, container.Summary{ID: "job", State: "running", Names: []string{"/job"}})
	SetHostGate(d.info.ID, p, time.Now(), "normal", 9000, map[string]Adopted{"worker": old, "job": old}, false)
	source := container.Resources{NanoCPUs: old.CPU, Memory: old.Memory}
	a, _ := recreateAdoption(t, d, "worker", source)
	b, newJob := recreateAdoption(t, d, "job", source)
	gap := time.Now()
	SetHostGate(d.info.ID, p, gap, "normal", 9000, nil, false)
	checkRecreateCapacity(t, d, nano/5)
	a.Close()
	checkRecreateCapacity(t, d, nano/5)
	d.items[1] = newJob
	b.CommitReplacement(newJob.ID)
	b.CompleteReplacement()
	b.Close()
	SetHostGate(d.info.ID, p, gap, "normal", 9000, nil, false)
	checkRecreateCapacity(t, d, nano*3/2)
}

func TestRecentlyStartedAdoptionMissingFromLastSample(t *testing.T) {
	d, p, old := setRecreateAdoption(t)
	// Neither a prior sample nor the label-filtered list saw this source.
	SetHostGate(d.info.ID, p, time.Now(), "normal", 9000, nil, false)
	d.items = nil
	up, _ := recreateAdoption(t, d, "worker", container.Resources{NanoCPUs: old.CPU, Memory: old.Memory})
	checkRecreateCapacity(t, d, nano/5)
	up.Close()
	checkRecreateCapacity(t, d, nano/5)
}
