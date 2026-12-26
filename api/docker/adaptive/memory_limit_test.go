package adaptive

import (
	"fmt"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/resourcemetrics"
	"github.com/stretchr/testify/require"
)

func TestGrowthUsesHostPageSize(t *testing.T) {
	// Each supported page size produces a different effective limit.
	const requested = 256<<20 + 60<<10 + 127
	for _, tc := range []struct {
		name                   string
		endpoint               portainer.EndpointType
		pageSize, reportedPage int
		grow                   bool
	}{
		{"local", portainer.DockerEnvironment, 4096, 4096, true},
		{"agent 16 KiB", portainer.AgentOnDockerEnvironment, 16384, 16384, true},
		{"agent 64 KiB", portainer.AgentOnDockerEnvironment, 65536, 65536, true},
		{"agent legacy", portainer.AgentOnDockerEnvironment, 0, 4096, true},
		{"agent wrong page", portainer.AgentOnDockerEnvironment, 4096, 65536, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, e, ep, p := fixture(t)
			ep.Type = tc.endpoint
			p.MemoryGrowth = true
			p.MemoryReservation, p.CPUWeights = false, false
			e.usage.PageSize = tc.pageSize
			r := e.resources["worker"]
			r.Memory, r.MemorySwap = requested, requested
			e.resources["worker"] = r
			h := activate(t, c, e, ep, p)
			e.usage.CPU.Used = resourcemetrics.Number(.1)
			reported := requested / tc.reportedPage * tc.reportedPage
			e.stats = fmt.Sprintf(`{"id":"worker","memory_stats":{"limit":%d,"usage":%d}}`, reported, reported)
			measure(t, c, e, h, p.Samples)
			after := e.resources["worker"].Memory
			if tc.grow {
				require.Greater(t, after, r.Memory)
				require.LessOrEqual(t, after, r.Memory+r.Memory/10)
				require.Equal(t, after, e.resources["worker"].MemorySwap)
			} else {
				require.Equal(t, r.Memory, after)
			}
		})
	}
}

func TestNeedsMemoryUsesEffectiveLimit(t *testing.T) {
	const effective = 256 << 20
	const hard = effective + 2862
	const threshold = 214748365 // 80% of 256 MiB, rounded up.
	for _, tc := range []struct {
		name, id     string
		usage, cache int
		want         bool
	}{
		{"at 80 percent", "worker", threshold, 0, true},
		{"below by one byte", "worker", threshold - 1, 0, false},
		{"reclaimable cache", "worker", effective, effective - threshold + 1, false},
		{"cache exceeds usage", "worker", threshold, threshold + 1, false},
		{"usage exceeds limit", "worker", effective + 1, 0, false},
		{"different container", "other", effective, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &testEngine{stats: fmt.Sprintf(`{"id":%q,"memory_stats":{"limit":%d,"usage":%d,"stats":{"inactive_file":%d}}}`, tc.id, effective, tc.usage, tc.cache)}
			require.Equal(t, tc.want, needsMemory(t.Context(), e, "worker", hard, 4096))
		})
	}
}
