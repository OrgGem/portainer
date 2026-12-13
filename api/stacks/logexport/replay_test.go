package logexport

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCollectorReplayPublication(t *testing.T) {
	h := retentionHost(t)
	path := testStack + "2026/11/29/12.replay-" + strings.Repeat("f", 64) + ".jsonl"
	name := testPrefix + path
	rows := []byte("row\nrow\n")
	require.NoError(t, h.PublishReplay(t.Context(), name, rows))
	budget := h.RemainingBytes()
	// Simulate a retry after publishing the segment but before the DB commit.
	require.NoError(t, h.PublishReplay(t.Context(), name, rows))
	require.Equal(t, budget, h.RemainingBytes())
	require.ErrorIs(t, h.PublishReplay(t.Context(), name, []byte("one\ntwo\n")), ErrConflict)
	b, err := h.root.ReadFile(name)
	require.NoError(t, err)
	require.Equal(t, rows, b)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, h.PublishReplay(ctx, name+"2", rows), context.Canceled)
	require.ErrorIs(t, h.PublishReplay(t.Context(), "../bad", rows), ErrInvalid)
	now := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	policy := RetentionPolicy{ContinuousDays: 1}
	manual, expired := expiredExport(path, now.AddDate(0, 0, -2), now, policy)
	require.False(t, manual)
	require.True(t, expired)
	for _, v := range []string{path + ".partial", strings.Replace(path, "replay-", "other-", 1), strings.Replace(path, "replay-f", "replay-", 1)} {
		_, expired = expiredExport(v, now.AddDate(0, 0, -2), now, policy)
		require.False(t, expired)
	}
}
