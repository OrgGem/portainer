package runtimepolicy

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProcessRestartedRequiresBothTimestamps(t *testing.T) {
	at := time.Date(2026, time.December, 26, 12, 0, 0, 0, time.UTC)
	stamp := func(offset time.Duration) string { return at.Add(offset).Format(time.RFC3339Nano) }
	r := Recovery{At: at, StoppingSince: stamp(-time.Minute)}
	// A restart before Stop was reported ambiguous is not evidence that
	// the outstanding Stop cannot still terminate the new process.
	for _, current := range []string{"", "invalid", stamp(-time.Minute), stamp(-5 * time.Second), stamp(0)} {
		require.False(t, r.ProcessRestarted(current), current)
	}
	require.True(t, r.ProcessRestarted(stamp(time.Nanosecond)))
	r.StoppingSince = stamp(time.Second)
	require.False(t, r.ProcessRestarted(stamp(time.Second)))
	require.True(t, r.ProcessRestarted(stamp(2*time.Second)))
	r.StoppingSince = "invalid"
	require.False(t, r.ProcessRestarted(stamp(2*time.Second)))
	r.StoppingSince = "" // Legacy records may only have an outcome timestamp.
	require.True(t, r.ProcessRestarted(stamp(time.Second)))
	r.At = time.Time{}
	require.False(t, r.ProcessRestarted(stamp(time.Second)))
}
