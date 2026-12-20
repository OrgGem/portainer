package logexport

import (
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/stretchr/testify/require"
)

const testHost = "4a570e69-0b9f-4432-b4c8-77ec45ad22ab"
const testPrefix = "env-1/host-" + testHost + "/"
const testRule = "rule-1e970aba-bb5e-42c2-b4ed-44b3d286990b/v1/"
const testStack = "stack-33/app/manual/api/" + testRule
const testJob = "manual/4405c600-531f-4ff6-965f-c9df1ee40ef4.json"

func retentionHost(t *testing.T) *Host {
	t.Helper()
	t.Setenv("PORTAINER_LOG_EXPORT_MAX_MIB", "1")
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	h, err := OpenHost(t.Context(), dir, "")
	require.NoError(t, err)
	require.EqualValues(t, 1<<20, h.LimitBytes())
	return h
}
func putExport(t *testing.T, h *Host, name string, age time.Time, data string) {
	t.Helper()
	require.NoError(t, h.root.MkdirAll(path.Dir(name), 0700))
	require.NoError(t, h.root.WriteFile(name, []byte(data), 0600))
	require.NoError(t, os.Chtimes(filesystem.JoinPaths(h.path, name), age, age))
}

func TestHostRetentionPreviewIsolationAndQuota(t *testing.T) {
	h := retentionHost(t)
	now := time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -20)
	hourly := testPrefix + testStack + "2026/11/29/12.jsonl"
	manual := testPrefix + "container-" + strings.Repeat("c", 64) + "/archive/" + testRule + testJob
	putExport(t, h, hourly, old, strings.Repeat("x", 1<<20))
	putExport(t, h, manual, now.AddDate(0, 0, -7), "abc")
	kept := []string{
		testPrefix + testStack + "2026/11/29/13.csv", // not yet 14 days since the hour closed
		testPrefix + testStack + "2026/12/13/13.tsv",
		testPrefix + testStack + "2026/13/29/12.jsonl",
		testPrefix + testStack + "2026/11/28/12.json",
		testPrefix + testStack + "2026/11/28/12.csv", // recently sent to Vector
		testPrefix + testStack + "2026/11/28/11.csv", // appended recently
		testPrefix + testStack + testJob + ".partial",
		testPrefix + testStack + "manual/other.json",
		testPrefix + testStack + testJob, // manual output less than seven days old
		testPrefix + "other.csv",
		"env-1/host-2bfe9a10-a94a-47a4-9da3-d9531d99694a/" + testStack + testJob,
		"env-2/host-" + testHost + "/" + testStack + testJob,
		".vector-configuration.json",
	}
	for i, name := range kept {
		modified := old
		if i == 5 || i == 8 {
			modified = now.AddDate(0, 0, -1)
		}
		putExport(t, h, name, modified, "keep")
	}
	h.measure()
	require.False(t, h.Available())
	h.mu.Lock()
	h.recent[kept[4]] = time.Now()
	h.mu.Unlock()
	policy := RetentionPolicy{ContinuousDays: 14, ManualDays: 7}
	report, err := h.Retain(t.Context(), 1, testHost, policy, now, false)
	require.NoError(t, err)
	require.Equal(t, FileCount{1, 1 << 20}, report.Continuous)
	require.Equal(t, FileCount{1, 3}, report.Manual)
	require.Zero(t, report.Removed)
	require.FileExists(t, filesystem.JoinPaths(h.path, hourly))
	require.FileExists(t, filesystem.JoinPaths(h.path, manual))
	policy.ManualDays = 0
	report, err = h.Retain(t.Context(), 1, testHost, policy, now, true)
	require.NoError(t, err)
	require.Equal(t, FileCount{1, 1 << 20}, report.Removed)
	require.True(t, h.Available())
	require.NoFileExists(t, filesystem.JoinPaths(h.path, hourly))
	require.FileExists(t, filesystem.JoinPaths(h.path, manual))
	policy.ContinuousDays = 0
	policy.ManualDays = 7
	report, err = h.Retain(t.Context(), 1, testHost, policy, now, true)
	require.NoError(t, err)
	require.Equal(t, FileCount{1, 3}, report.Removed)
	require.NoFileExists(t, filesystem.JoinPaths(h.path, manual))
	for _, name := range kept {
		require.FileExists(t, filesystem.JoinPaths(h.path, name))
	}
	report, err = h.Retain(t.Context(), 1, testHost, policy, now, true)
	require.NoError(t, err)
	require.Zero(t, report.Removed)
}

func TestRetentionSkipsSymlinksAndInvalidPolicies(t *testing.T) {
	h := retentionHost(t)
	target := "env-1/unrelated/" + testStack + testJob
	putExport(t, h, target, time.Now().AddDate(0, 0, -100), "keep")
	link := filesystem.JoinPaths(h.path, strings.TrimSuffix(testPrefix, "/"))
	require.NoError(t, os.Symlink("unrelated", link))
	policy := RetentionPolicy{ManualDays: 1}
	_, err := h.Retain(t.Context(), 1, testHost, policy, time.Now(), true)
	require.ErrorIs(t, err, ErrStorage)
	require.FileExists(t, filesystem.JoinPaths(h.path, target))
	require.NoError(t, os.Remove(link))
	require.NoError(t, h.root.MkdirAll(testPrefix+testStack, 0700))
	require.NoError(t, os.Symlink(filesystem.JoinPaths(h.path, "env-1/unrelated/"+testStack+"manual"), filesystem.JoinPaths(h.path, testPrefix+testStack+"manual")))
	report, err := h.Retain(t.Context(), 1, testHost, policy, time.Now(), true)
	require.NoError(t, err)
	require.Zero(t, report.Removed)
	require.FileExists(t, filesystem.JoinPaths(h.path, target))
	for _, p := range []RetentionPolicy{{}, {ContinuousDays: -1, ManualDays: 1}, {ManualDays: 3651}} {
		_, err = h.Retain(t.Context(), 1, testHost, p, time.Now(), true)
		require.ErrorIs(t, err, ErrInvalid)
	}
	_, err = h.Retain(t.Context(), 1, "../unrelated", policy, time.Now(), true)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestPlainLogRetentionAndPartitions(t *testing.T) {
	now := time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -20)
	policy := RetentionPolicy{ContinuousDays: 14, ManualDays: 7}
	for _, file := range []string{"12.log", "12.replay-" + strings.Repeat("d", 64) + ".log"} {
		hour, codec, ok := ArchivePartition(file)
		require.True(t, ok)
		require.Equal(t, 12, hour)
		require.Equal(t, "log", codec)
		name := testStack + "2026/11/29/" + file
		manual, expired := expiredExport(name, old, now, policy)
		require.True(t, expired)
		require.False(t, manual)
		_, expired = expiredExport(name+".partial", old, now, policy)
		require.False(t, expired)
	}
	manual, expired := expiredExport(testStack+strings.TrimSuffix(testJob, ".json")+".log", old, now, policy)
	require.True(t, manual)
	require.True(t, expired)
}
