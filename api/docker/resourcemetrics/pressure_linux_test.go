//go:build linux

package resourcemetrics

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHostPressureCounters(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "proc/pressure"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "proc/pressure/memory"), []byte(
		"some avg10=78.00 avg60=1.10 avg300=2.20 total=1333\n"+
			"full avg10=4.25 avg60=3.40 avg300=8.00 total=655\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "proc/vmstat"), []byte(
		"pgmajfault 101\noom_kill 4294967297\noom_kill_other 19\n"), 0600))
	u := Host(t.Context(), root, Info{})
	require.NotNil(t, u.MemoryPSI)
	require.Equal(t, 4.25, *u.MemoryPSI)
	require.NotNil(t, u.OOMKills)
	require.Equal(t, uint64(4294967297), *u.OOMKills)
}

func TestReadPressureOptionalCounters(t *testing.T) {
	for _, tc := range []struct {
		name, psi, vmstat string
		hasPSI, hasOOM    bool
	}{
		{"missing files", "", "", false, false},
		{"measured zero", "full avg10=0.00", "oom_kill 0", true, true},
		{"partial PSI only", "some avg10=9.55", "oom_kill 0", false, true},
		{"wrong averaging period", "full avg60=2.5", "pgfault 99", false, false},
		{"out of range", "full avg10=101", "oom_kill -1", false, false},
		{"malformed PSI", "full avg10=NaN", "oom_kill 0", false, true},
		{"malformed OOM", "full avg10=0", "oom_kill unknown", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, "proc/pressure"), 0700))
			for name, content := range map[string]string{"proc/pressure/memory": tc.psi, "proc/vmstat": tc.vmstat} {
				if content != "" {
					require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0600))
				}
			}
			var u Usage
			readPressure(root, &u)
			require.Equal(t, tc.hasPSI, u.MemoryPSI != nil)
			require.Equal(t, tc.hasOOM, u.OOMKills != nil)
			if u.MemoryPSI != nil {
				require.Zero(t, *u.MemoryPSI)
			}
			if u.OOMKills != nil {
				require.Zero(t, *u.OOMKills)
			}
		})
	}
}
