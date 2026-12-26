package resourcemetrics

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseMemorySnapshot(t *testing.T) {
	m, err := parseMemory([]byte("MemTotal: 123 kB\nMemFree: 1 kB\nMemAvailable: 42 kB\n"))
	require.NoError(t, err)
	require.Equal(t, MemorySnapshot{Total: 123 * 1024, Available: 42 * 1024}, m)
	m, err = parseMemory([]byte("MemTotal: 123 kB\nMemAvailable: 0 kB\n"))
	require.NoError(t, err)
	require.Zero(t, m.Available)
	for _, raw := range []string{
		"MemAvailable: 1 kB", "MemTotal: 10 kB", "MemTotal: 10 kB\nMemAvailable: 11 kB",
		"MemTotal: 10 kB\nMemAvailable: -1 kB", "MemTotal: 10 kB\nMemAvailable: 1",
		"MemTotal: 10 kB\nMemAvailable: 2 kB\nMemAvailable: 1 kB",
		"MemTotal: 9007199254740992 kB\nMemAvailable: 1 kB",
	} {
		_, err = parseMemory([]byte(raw))
		require.Error(t, err, raw)
	}
}
