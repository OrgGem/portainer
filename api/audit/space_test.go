//go:build linux || darwin || freebsd || windows

package audit

import (
	"math"
	"testing"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/stretchr/testify/require"
)

func TestDiskNearlyFull(t *testing.T) {
	dir := t.TempDir()
	require.False(t, DiskNearlyFull(dir, 0))
	require.True(t, DiskNearlyFull(dir, math.MaxInt64/MiB))
	// Not measurable is not full.
	require.False(t, DiskNearlyFull(filesystem.JoinPaths(dir, "missing"), 64))
}
