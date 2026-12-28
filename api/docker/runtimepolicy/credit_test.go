package runtimepolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

// Existing replacement fixtures model a fully resident predecessor. Tests
// below also supply live counters independent of the immutable label.
func (d *engine) ContainerInspect(_ context.Context, id string) (container.InspectResponse, error) {
	for _, item := range d.items {
		if item.ID != id {
			continue
		}
		cpu, memory, _ := Allocation(item.Labels)
		return container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{
			ID: id, State: &container.State{Running: item.State == "running", StartedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)},
			HostConfig: &container.HostConfig{Resources: container.Resources{NanoCPUs: cpu, Memory: memory}},
		}}, nil
	}
	return container.InspectResponse{}, errors.New("missing container")
}

func (d *engine) ContainerStatsOneShot(ctx context.Context, id string) (container.StatsResponseReader, error) {
	old, err := d.ContainerInspect(ctx, id)
	if err != nil {
		return container.StatsResponseReader{}, err
	}
	return statsFor(id, old.HostConfig.Memory, old.HostConfig.Memory, "anon")
}

func statsFor(id string, hard, anon int64, key string) (container.StatsResponseReader, error) {
	b, err := json.Marshal(container.StatsResponse{ID: id, Read: time.Now().UTC(), MemoryStats: container.MemoryStats{
		Usage: uint64(hard), Limit: uint64(hard), Stats: map[string]uint64{key: uint64(anon)},
	}})
	return container.StatsResponseReader{Body: io.NopCloser(bytes.NewReader(b))}, err
}

type measuredEngine struct {
	*engine
	resources                                     map[string]container.Resources
	hard, anon                                    map[string]int64
	statsKey                                      string
	restarted, paused, offline, badID, wrongLimit bool
	noID                                          bool
	reads                                         []string
}

func (d *measuredEngine) ContainerInspect(ctx context.Context, id string) (container.InspectResponse, error) {
	d.reads = append(d.reads, id)
	x, err := d.engine.ContainerInspect(ctx, id)
	if err != nil {
		return x, err
	}
	x.HostConfig.Memory = d.hard[id]
	if res, ok := d.resources[id]; ok {
		x.HostConfig.Resources = res
	}
	x.State.Paused = d.paused
	if d.restarted {
		x.State.StartedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return x, nil
}

func (d *measuredEngine) ContainerStatsOneShot(_ context.Context, id string) (container.StatsResponseReader, error) {
	if d.offline {
		return container.StatsResponseReader{}, errors.New("unavailable stats")
	}
	hard, anon := d.hard[id], d.anon[id]
	if d.badID {
		id = "something-else"
	}
	if d.noID {
		id = ""
	}
	if d.wrongLimit {
		hard++
	}
	return statsFor(id, hard, anon, d.statsKey)
}

func TestReplacementCreditBoundedByLiveMemory(t *testing.T) {
	for _, kind := range []string{"compose", "recreate"} {
		t.Run(kind, func(t *testing.T) {
			d, p := enforcing(t)
			d.items = []container.Summary{servingReplica("old", 1000)}
			live := &measuredEngine{engine: d, hard: map[string]int64{"old": 100 * mib}, anon: map[string]int64{"old": 100 * mib}, statsKey: "anon"}
			p.MinAvailableMiB = 2000
			SetGate(d.info.ID, p, time.Now().Add(-time.Second), "elevated", 2400)
			up, err := BeginReplacement(t.Context(), live, enabled())
			require.NoError(t, err)
			defer up.Close()
			if kind == "compose" {
				up.ReplaceService("lab", "api")
			} else {
				up.ReplaceContainer("old")
			}
			apply := func(memory int64) error {
				return up.ApplyTo(&container.HostConfig{Resources: container.Resources{Memory: memory}}, map[string]string{}, 1, "old", "lab", "api")
			}
			require.ErrorContains(t, apply(1000*mib), "minimum available")
			require.NoError(t, apply(500*mib))
			require.EqualValues(t, 400*mib, up.requested)
			require.Zero(t, up.freeBytes)
			require.NoError(t, up.ReserveDeployment())
			require.EqualValues(t, 400*mib, PendingMemory(d.info.ID, up.gate.sampleAt))
			if kind == "recreate" {
				require.EqualValues(t, 1000*mib, PendingMemory(d.info.ID, time.Now()), "rollback must still cover the prior reservation")
			}
		})
	}
}

func TestReplacementCreditUsesVerifiedAnonymousRAM(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*measuredEngine)
		want int64
	}{
		{"cgroup v2", func(*measuredEngine) {}, 600},
		{"cgroup v1", func(d *measuredEngine) { d.statsKey = "total_rss" }, 600},
		{"no ID, as on Docker 28", func(d *measuredEngine) { d.noID = true }, 600},
		{"cache only", func(d *measuredEngine) { d.statsKey = "cache" }, 1000},
		{"mismatched stats", func(d *measuredEngine) { d.badID = true }, 1000},
		{"counter limit changed", func(d *measuredEngine) { d.wrongLimit = true }, 1000},
		{"stats unavailable", func(d *measuredEngine) { d.offline = true }, 1000},
		{"paused", func(d *measuredEngine) { d.paused = true }, 1000},
		{"restarted since sample", func(d *measuredEngine) { d.restarted = true }, 1000},
		{"invalid usage", func(d *measuredEngine) { d.anon["old"] = 1001 * mib }, 1000},
		{"missing hard cap", func(d *measuredEngine) { d.hard["old"] = 0 }, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, p := enforcing(t)
			d.items = []container.Summary{servingReplica("old", 1000)}
			live := &measuredEngine{engine: d, hard: map[string]int64{"old": 1000 * mib}, anon: map[string]int64{"old": 400 * mib}, statsKey: "anon"}
			tc.edit(live)
			SetGate(d.info.ID, p, time.Now().Add(-time.Second), "normal", 3500)
			a, err := BeginReplacement(t.Context(), live, enabled())
			require.NoError(t, err)
			defer a.Close()
			a.ReplaceService("lab", "api")
			require.NoError(t, a.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "", "lab", "api"))
			require.EqualValues(t, tc.want*mib, a.requested)
		})
	}
}

func TestScaleDownCreditsSmallestVerifiedReplica(t *testing.T) {
	d, p := enforcing(t)
	d.items = []container.Summary{servingReplica("one", 1000), servingReplica("two", 1000), servingReplica("other", 1000)}
	d.items[2].Labels["com.docker.compose.service"] = "other"
	live := &measuredEngine{engine: d, hard: map[string]int64{"one": 1000 * mib, "two": 200 * mib}, anon: map[string]int64{"one": 900 * mib, "two": 100 * mib}, statsKey: "anon"}
	SetGate(d.info.ID, p, time.Now().Add(-time.Second), "normal", 3500)
	a, err := BeginReplacement(t.Context(), live, enabled())
	require.NoError(t, err)
	defer a.Close()
	a.ReplaceService("lab", "api")
	require.NoError(t, a.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "", "lab", "api"))
	require.EqualValues(t, 900*mib, a.requested)
	require.ElementsMatch(t, []string{"one", "two"}, live.reads)
}

func TestReplacementRecheckLosesUnverifiedCredit(t *testing.T) {
	d, p := enforcing(t)
	d.items = []container.Summary{servingReplica("old", 1000)}
	live := &measuredEngine{engine: d, hard: map[string]int64{"old": 1000 * mib}, anon: map[string]int64{"old": 300 * mib}, statsKey: "anon"}
	SetGate(d.info.ID, p, time.Now().Add(-time.Second), "elevated", 2400)
	a, err := BeginReplacement(t.Context(), live, enabled())
	require.NoError(t, err)
	defer a.Close()
	a.ReplaceContainer("old")
	apply := func(memory int64) error {
		return a.Apply(&container.HostConfig{Resources: container.Resources{Memory: memory}}, map[string]string{}, 1)
	}
	require.ErrorContains(t, apply(1000*mib), "minimum available")
	live.offline = true
	require.ErrorContains(t, apply(700*mib), "minimum available")
	require.NoError(t, apply(400*mib))
	require.EqualValues(t, 400*mib, a.requested)
}

func TestReplacementCreditBudgetIsBounded(t *testing.T) {
	d, p := enforcing(t)
	live := &measuredEngine{engine: d, hard: map[string]int64{}, anon: map[string]int64{}, statsKey: "anon"}
	for i := range 49 {
		id := fmt.Sprint(i)
		d.items = append(d.items, servingReplica(id, 1000))
		live.hard[id], live.anon[id] = 1000*mib, 1000*mib
	}
	SetGate(d.info.ID, p, time.Now().Add(-time.Second), "normal", 4000)
	a, err := BeginReplacement(t.Context(), live, enabled())
	require.NoError(t, err)
	defer a.Close()
	a.ReplaceService("lab", "api")
	require.NoError(t, a.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "", "lab", "api"))
	require.Len(t, live.reads, 48)
	require.EqualValues(t, 1000*mib, a.requested, "scale down cannot assume an unverified replica frees any RAM")
}

func TestOverBudgetReplacementCannotExpandLowerLiveHardLimit(t *testing.T) {
	d, p := enforcing(t)
	d.items = []container.Summary{servingReplica("old", 1000)}
	live := &measuredEngine{engine: d, hard: map[string]int64{"old": 100 * mib}, anon: map[string]int64{"old": 100 * mib}, statsKey: "anon"}
	SetHostGate(d.info.ID, p, time.Now().Add(-time.Second), "normal", 9000, nil, true)
	a, err := BeginReplacement(t.Context(), live, enabled())
	require.NoError(t, err)
	defer a.Close()
	a.ReplaceService("lab", "api")
	require.ErrorContains(t, a.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "", "lab", "api"), "must not increase")
	require.NoError(t, a.ApplyTo(&container.HostConfig{Resources: container.Resources{Memory: 100 * mib}}, map[string]string{}, 1, "", "lab", "api"))
}

func TestOverBudgetComposeChecksEveryLiveReplica(t *testing.T) {
	const ram = 100 * mib
	for _, tc := range []struct {
		name               string
		current, requested container.Resources
		want               string
	}{
		{"unchanged", container.Resources{NanoCPUs: 200000000}, container.Resources{NanoCPUs: 200000000}, ""},
		{"throttled", container.Resources{NanoCPUs: 200000000}, container.Resources{NanoCPUs: 800000000}, "must not increase"},
		{"CFS default period", container.Resources{CPUQuota: 20000}, container.Resources{CPUQuota: 40000, CPUPeriod: 200000}, ""},
		{"CFS to nanocores", container.Resources{CPUQuota: 20000}, container.Resources{NanoCPUs: 200000001}, "must not increase"},
		{"sub-nanocore growth", container.Resources{CPUQuota: 10001, CPUPeriod: 30000}, container.Resources{NanoCPUs: 333366667}, "must not increase"},
		{"unbounded", container.Resources{}, container.Resources{NanoCPUs: 200000000}, "Cannot verify"},
		{"ambiguous", container.Resources{CPUQuota: 20000, NanoCPUs: 200000000}, container.Resources{NanoCPUs: 200000000}, "Cannot verify"},
		{"invalid period", container.Resources{CPUQuota: 20000, CPUPeriod: 50}, container.Resources{NanoCPUs: 200000000}, "Cannot verify"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, p := enforcing(t)
			// Scale down from two replicas. Compose may keep either ID.
			d.items = []container.Summary{servingReplica("normal", 1000), servingReplica("throttled", 1000)}
			tc.current.Memory, tc.requested.Memory = ram, ram
			live := &measuredEngine{engine: d, resources: map[string]container.Resources{
				"normal":    {NanoCPUs: 800000000, Memory: ram},
				"throttled": tc.current,
			}}
			SetHostGate(d.info.ID, p, time.Now().Add(-time.Second), "normal", 6000, nil, true)
			a, err := BeginReplacement(t.Context(), live, enabled())
			require.NoError(t, err)
			defer a.Close()
			a.ReplaceService("lab", "api")
			labels := map[string]string{}
			err = a.ApplyTo(&container.HostConfig{Resources: tc.requested}, labels, 1, "", "lab", "api")
			require.ElementsMatch(t, []string{"normal", "throttled"}, live.reads)
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
				require.NotContains(t, labels, Label)
				require.Zero(t, a.requested)
				return
			}
			require.NoError(t, err)
			require.NoError(t, a.ReserveDeployment())
		})
	}
}

func TestOverBudgetComposeRetriesRequireFreshInspect(t *testing.T) {
	d, p := enforcing(t)
	d.items = []container.Summary{servingReplica("legacy", 100)}
	delete(d.items[0].Labels, Label)
	live := &measuredEngine{engine: d, resources: map[string]container.Resources{"legacy": {NanoCPUs: 200000000, Memory: 100 * mib}}}
	// An unlimited adopted baseline cannot override a newer finite cap.
	SetHostGate(d.info.ID, p, time.Now().Add(-time.Second), "normal", 6000, map[string]Adopted{"legacy": {}}, true)
	a, err := BeginReplacement(t.Context(), live, enabled())
	require.NoError(t, err)
	defer a.Close()
	a.ReplaceService("lab", "api")
	apply := func(cpu, ram int64) error {
		return a.ApplyTo(&container.HostConfig{Resources: container.Resources{NanoCPUs: cpu, Memory: ram * mib}}, map[string]string{}, 1, "", "lab", "api")
	}
	require.ErrorContains(t, apply(300000000, 100), "must not increase")
	require.ErrorContains(t, apply(200000000, 101), "must not increase")
	live.paused = true
	require.ErrorContains(t, apply(200000000, 100), "Cannot verify")
	live.paused = false
	require.NoError(t, apply(200000000, 100))
	require.Len(t, live.reads, 4)
	require.EqualValues(t, 100*mib, a.requested)
}
