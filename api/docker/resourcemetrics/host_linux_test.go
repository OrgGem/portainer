//go:build linux

package resourcemetrics

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestHostPathsConfinedAndMountsFiltered(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "data"), 0700))
	require.NoError(t, os.Symlink("/etc", filepath.Join(root, "escape")))
	require.Nil(t, HostFilesystem(root, "/escape/passwd"))
	require.Nil(t, HostFilesystem(root, "/../../etc/passwd"))
	require.NotNil(t, HostFilesystem(root, "/data"))
	require.NoError(t, unix.Mkfifo(filepath.Join(root, "pipe.fifo"), 0600))
	// Opening a FIFO with O_NONBLOCK must return promptly instead of hanging.
	require.NotNil(t, HostFilesystem(root, "/pipe.fifo"))
	mounts := hostMounts(t.Context(), root, "1 0 8:1 / / rw - ext4 /dev/sda rw\n2 1 8:1 / /data ro - ext4 /dev/sda ro\n3 1 0:1 / /proc rw - proc proc rw\n4 1 8:1 / /data rw - ext4 /dev/sda rw\n")
	require.Len(t, mounts, 2)
	require.True(t, mounts[1].ReadOnly)
	require.NotNil(t, mounts[0].Data.Total)
	prioritizeMounts(mounts, "/data/docker")
	dedup := distinctFilesystems(mounts)
	require.Len(t, dedup, 1)
	require.Equal(t, "/data", dedup[0].Target)
}

func TestDockerFilesystemShownBeforeBootPartition(t *testing.T) {
	mounts := []Mount{{Target: "/boot"}, {Target: "/"}, {Target: "/var/lib"}}
	prioritizeMounts(mounts, "/var/lib/docker")
	require.Equal(t, "/var/lib", mounts[0].Target)
	require.Equal(t, "/", mounts[1].Target)
}

func TestCPUTicksExcludeGuestAndCountIOWaitIdle(t *testing.T) {
	total, idle, err := cpuTicks([]byte("cpu  10 20 30 40 50 60 70 80 90 100\n"))
	require.NoError(t, err)
	require.Equal(t, uint64(360), total)
	require.Equal(t, uint64(90), idle)
}

func TestHostMemorySamplePrecedesSlowStorage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var readMemory, handoff time.Time
		u := sampleHost(t.Context(), t.TempDir(), Info{NCPU: 4}, func(_, name string) ([]byte, error) {
			switch name {
			case "proc/meminfo":
				readMemory = time.Now().UTC()
				time.Sleep(time.Millisecond)
				return []byte("MemTotal: 10240000 kB\nMemAvailable: 3481600 kB\n"), nil
			case "proc/1/mountinfo":
				// Docker restarts the replacement after the RAM read,
				// while a slow mount is still being sampled.
				handoff = time.Now().UTC()
				time.Sleep(3 * time.Second)
			}
			return nil, os.ErrNotExist
		})
		require.NotNil(t, u.Memory.Used)
		require.Equal(t, os.Getpagesize(), u.PageSize)
		require.EqualValues(t, 3400<<20, *u.Memory.Total-*u.Memory.Used)
		require.Equal(t, readMemory, u.SampledAt)
		require.True(t, u.SampledAt.Before(handoff))
		require.NotNil(t, u.StorageSampledAt)
		require.Equal(t, time.Now().UTC(), *u.StorageSampledAt)
	})
}
