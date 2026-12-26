package runtimepolicy

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
)

func TestMatchesMemoryLimit(t *testing.T) {
	const hard = 512*mib + 60*1024 + 127
	for _, page := range []int{4096, 8192, 16384, 32768, 65536} {
		t.Run(fmt.Sprint(page), func(t *testing.T) {
			effective := uint64(hard / page * page)
			require.True(t, MatchesMemoryLimit(hard, hard, page))
			require.True(t, MatchesMemoryLimit(hard, effective, page))
			require.True(t, MatchesMemoryLimit(hard, effective, 0), "legacy Agent")
			require.False(t, MatchesMemoryLimit(hard, effective+1, page))
			require.False(t, MatchesMemoryLimit(hard, effective-1, 0), "no blanket tolerance")
			require.False(t, MatchesMemoryLimit(hard, effective-uint64(page), page))
			require.False(t, MatchesMemoryLimit(hard, effective+uint64(page), page))
			require.False(t, MatchesMemoryLimit(hard, effective, 10000), "unknown page size")
		})
	}
	require.False(t, MatchesMemoryLimit(hard, 512*mib, 4096), "a valid 64 KiB floor is not valid on a 4 KiB host")
	require.False(t, MatchesMemoryLimit(0, 0, 4096))
	require.False(t, MatchesMemoryLimit(-1, ^uint64(0), 4096))
	require.False(t, MatchesMemoryLimit(hard, 0, 0))
	require.False(t, MatchesMemoryLimit(hard, hard+1, 0))
	require.False(t, MatchesMemoryLimit(512*mib, 512*mib-4096, 0))
}

type roundedStatsEngine struct {
	*measuredEngine
	effective int64
}

func (e *roundedStatsEngine) ContainerStatsOneShot(_ context.Context, id string) (container.StatsResponseReader, error) {
	return statsFor(id, e.effective, e.anon[id], "anon")
}

func TestReplacementCreditPageRounding(t *testing.T) {
	for _, kind := range []string{"compose", "recreate"} {
		t.Run(kind, func(t *testing.T) {
			d, p := enforcing(t)
			d.info.MemTotal = 16868503552
			_, hard := containerCeilings(d.info, enabled(), Rule{})
			require.EqualValues(t, 1686850350, hard)
			old := servingReplica("old", 1609)
			old.Labels[Label] = allocation{cpu: 800000000, memory: hard}.String()
			d.items = []container.Summary{old}
			live := &roundedStatsEngine{measuredEngine: &measuredEngine{
				engine: d,
				hard:   map[string]int64{"old": hard},
				anon:   map[string]int64{"old": 1500 * mib},
			}}
			for _, tc := range []struct {
				page      int
				effective int64
				allowed   bool
			}{
				{4096, 1686847488, true},
				{0, 1686847488, true},
				{4096, 1686847487, false},
				{4096, hard / 65536 * 65536, false},
				{65536, hard / 65536 * 65536, true},
			} {
				live.effective = tc.effective
				SetMeasuredHostGate(d.info.ID, p, time.Now().Add(-time.Second), "normal", 3600, tc.page, nil, false, "")
				up, err := BeginReplacement(t.Context(), live, enabled())
				require.NoError(t, err)
				if kind == "compose" {
					up.ReplaceService("lab", "api")
				} else {
					up.ReplaceContainer("old")
				}
				err = up.ApplyTo(&container.HostConfig{}, map[string]string{}, 1, "old", "lab", "api")
				up.Close()
				if !tc.allowed {
					require.ErrorContains(t, err, "minimum available", "page=%d reported=%d", tc.page, tc.effective)
					continue
				}
				require.NoError(t, err, "page=%d reported=%d", tc.page, tc.effective)
				require.Equal(t, hard-1500*mib, up.requested)
			}
		})
	}
}
