package runtimepolicy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/docker/docker/api/types/container"
)

type memoryReader interface {
	ContainerInspect(context.Context, string) (container.InspectResponse, error)
	ContainerStatsOneShot(context.Context, string) (container.StatsResponseReader, error)
}

// MatchesMemoryLimit checks an inspect value against the effective cgroup
// limit in stats. Linux can truncate the configured bytes to whole pages.
// Legacy Agents omit the page size, so accept only exact floors at known
// Linux base page sizes. Never use an arbitrary byte tolerance.
func MatchesMemoryLimit(configured int64, effective uint64, pageSize int) bool {
	if configured <= 0 || effective == 0 || effective > uint64(configured) {
		return false
	}
	if effective == uint64(configured) {
		return true
	}
	for _, size := range [...]int64{4096, 8192, 16384, 32768, 65536} {
		if (pageSize == 0 || int64(pageSize) == size) && configured-configured%size == int64(effective) {
			return true
		}
	}
	return false
}

// A label reserves aggregate capacity. It does not tell us how much RAM
// stopping a predecessor could release. Verify only selected running replicas
// and bound the total work under the daemon lock across the entire project.
// Unverified replicas receive zero credit, so the caller must have enough
// available RAM for their full replacement before stopping any service.
func replacementReader(ctx context.Context, cli Client, sampledAt time.Time, total int64, pageSize int) func(*replica) {
	reader, ok := cli.(memoryReader)
	if !ok {
		return nil
	}
	const maxReads = 48
	remaining := maxReads
	deadline := time.Now().Add(3 * time.Second)
	return func(r *replica) {
		// ApplyTo may be retried with a smaller request in this admission.
		// A failed second read must not reuse any earlier credit.
		r.live, r.credit = nil, 0
		if remaining == 0 || ctx.Err() != nil || !time.Now().Before(deadline) {
			return
		}
		remaining--
		child, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		details, err := reader.ContainerInspect(child, r.id)
		if err != nil || child.Err() != nil || details.ContainerJSONBase == nil || details.ID != r.id || details.HostConfig == nil {
			return
		}
		state := details.State
		if state == nil || !state.Running || state.Paused || state.Restarting || state.Dead || state.Status != "" && state.Status != container.StateRunning {
			return
		}
		hard := details.HostConfig.Memory
		if hard < 0 || hard > total {
			return
		}
		// Use the same bounded inspection for CPU and RAM. A verified
		// ceiling is independent of any credit for resident memory.
		r.live = details.HostConfig
		if r.memory <= 0 {
			return
		}
		started, err := time.Parse(time.RFC3339Nano, state.StartedAt)
		if err != nil || started.IsZero() || hard <= 0 {
			return
		}
		resp, err := reader.ContainerStatsOneShot(child, r.id)
		if err != nil || resp.Body == nil {
			return
		}
		defer resp.Body.Close()
		var stats container.StatsResponse
		// Docker 28 and older leave the ID out of a one-shot reading. The
		// request names the container, and an ID that is present must match.
		if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&stats) != nil || (stats.ID != "" && stats.ID != r.id) || child.Err() != nil {
			return
		}
		// StartedAt and Read use the daemon clock, which may differ from
		// the Server's. Do not credit a process started after the RAM sample.
		age := time.Since(sampledAt)
		if age < 0 || stats.Read.Sub(started) <= age {
			return
		}
		m := stats.MemoryStats
		if !MatchesMemoryLimit(hard, m.Limit, pageSize) || m.Usage > m.Limit {
			return
		}
		// Anonymous resident bytes only. File cache may already be included
		// in MemAvailable. Prefer hierarchical counters for cgroup v1.
		for _, key := range []string{"anon", "total_rss", "rss"} {
			if bytes, found := m.Stats[key]; found {
				if bytes <= m.Usage {
					r.credit = min(r.memory, hard, int64(bytes))
				}
				return
			}
		}
	}
}

// Verify a batch against a fresh host reading taken AFTER Docker stats.
// Never let a newer measurement release existing holds. Charge only the
// largest observed shortfall across all services in this admission.
func (a *Admission) verifyReplacement(old []replica) error {
	credit := false
	checkCompose := a.gate.overBudget && a.plan.containerID == ""
	for i := range old {
		if old[i].running && (old[i].memory > 0 || checkCompose) {
			a.readReplica(&old[i])
			credit = credit || old[i].credit > 0
		}
	}
	if !credit {
		return nil
	}
	if a.recheckMemory == nil {
		// Gates without a live reader may only pair readings collected together.
		if time.Since(a.gate.sampleAt) > 2*time.Second {
			for i := range old {
				old[i].credit = 0
			}
		}
		return nil
	}
	available, err := a.recheckMemory()
	if err != nil {
		return err
	}
	deficit := a.gate.usableMiB()*mib - available
	if deficit > a.refreshDebit {
		// A competing admission against this sample must see the same
		// lower starting balance, even if this replacement is rejected.
		capRecheckedMemory(a.info.ID, available)
		a.freeBytes -= deficit - a.refreshDebit
		a.refreshDebit = deficit
	}
	if a.freeBytes < 0 {
		return errors.New("insufficient host memory after rechecking replacement capacity")
	}
	return nil
}
