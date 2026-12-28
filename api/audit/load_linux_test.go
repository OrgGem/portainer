package audit

import (
	"os"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestAuditBurst is opt-in. It writes only to a fresh test directory and never
// binds a live HTTP server, starts a Docker workload or changes resource limits.
func TestAuditBurst(t *testing.T) {
	if os.Getenv("PORTAINER_AUDIT_LOAD_TEST") != "1" {
		t.Skip("opt-in audit ingestion test")
	}
	s, err := Open(t.Context(), t.TempDir(), testSettings(), nil)
	require.NoError(t, err)
	defer s.Close()
	runtime.GC()
	const pollInterval = 25 * time.Millisecond
	for _, tc := range []struct{ rate, seconds int }{{1, 8}, {10, 60}, {100, 60}, {500, 10}} {
		var startUsage, endUsage syscall.Rusage
		base := s.Status()
		total := tc.rate * tc.seconds
		timestamps := make([]time.Time, total)
		delays := make([]time.Duration, 0, total)
		sample := func() {
			visible := min(int(s.Tail("activity")-base.Count), total)
			for len(delays) < visible {
				delays = append(delays, time.Since(timestamps[len(delays)]))
			}
		}
		require.NoError(t, syscall.Getrusage(syscall.RUSAGE_SELF, &startUsage))
		start := time.Now()
		nextCheck := start.Add(pollInterval)
		for i := range total {
			target := start.Add(time.Duration(i) * time.Second / time.Duration(tc.rate))
			for nextCheck.Before(target) {
				time.Sleep(time.Until(nextCheck))
				sample()
				nextCheck = nextCheck.Add(pollInterval)
			}
			time.Sleep(time.Until(target))
			timestamps[i] = time.Now()
			s.Record(Event{Category: "container", Action: "container.start", ContainerID: "example", EnvironmentID: 1, Actor: Actor{ID: i%15 + 1, Type: "user", Name: "tester"}, Result: "succeeded", CorrelationID: NewID()})
		}
		for end := time.Now().Add(5 * time.Second); len(delays) < total && time.Now().Before(end); {
			time.Sleep(pollInterval)
			sample()
		}
		require.NoError(t, syscall.Getrusage(syscall.RUSAGE_SELF, &endUsage))
		after := s.Status()
		cpu := float64(endUsage.Utime.Nano()+endUsage.Stime.Nano()-startUsage.Utime.Nano()-startUsage.Stime.Nano()) / float64(time.Since(start))
		t.Logf("%d/s received %d/%d, dropped=%d, CPU=%.4f cores, peak RSS increase=%d KiB", tc.rate, after.Count-base.Count, total, after.Dropped-base.Dropped, cpu, endUsage.Maxrss-startUsage.Maxrss)
		if tc.rate <= 10 {
			require.Equal(t, base.Dropped, after.Dropped)
			require.Len(t, delays, total)
		}
		if len(delays) == total && after.Dropped == base.Dropped {
			slices.Sort(delays)
			t.Logf("p95 time to visibility (%s sample interval) %s", pollInterval, delays[total*95/100])
		}
	}
}
