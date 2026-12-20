package logsync

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func testJob() Job {
	return Job{
		Archive: "collector-1", Directory: "env-1/host-test/stack-1/postgres/rule-test/v2",
		Codec: "JSONL", Separator: ",",
		Settings: Settings{Pattern: "app_a_{YYYYMMDD}.{ext}", Timezone: "Asia/Ho_Chi_Minh", At: "00:15", Left: Trim{Mode: "none"}, Right: Trim{Mode: "none"}},
	}
}

var now = time.Date(2026, 12, 16, 10, 30, 0, 0, time.UTC)

func TestFilenameTrimAndSchedule(t *testing.T) {
	j := testJob()
	require.NoError(t, j.Validate())
	day, err := j.Day("2026-12-15", now)
	require.NoError(t, err)
	require.Equal(t, "2026-12-14T17:00:00Z", day.UTC().Format(time.RFC3339))
	require.Equal(t, "app_a_20261215.jsonl", j.Filename(day, j.Codec))
	for _, pattern := range []string{"name", "a_{YYYY}{DD}", "z/{YYYYMMDD}", ".{YYYYMMDD}", "{YYYYMMDD}.csv", "{YYYYMMDD}_{name}", "{YYYYMMDD}..log", "a_{YYYYMMDD}."} {
		j.Pattern = pattern
		require.Error(t, j.Validate(), pattern)
	}
	j.Pattern = "postgres.app_a_{dd}-{mm}-{yyyy}.log"
	require.NoError(t, j.Validate())
	require.Equal(t, "postgres.app_a_15-12-2026.log", j.Filename(day, j.Codec))
	j.Pattern = "app_{yyyymmdd}"
	require.NoError(t, j.Validate())
	j.Left = Trim{Mode: "custom", Characters: " [★"}
	j.Right = Trim{Mode: "custom", Characters: " ]!"}
	require.NoError(t, j.Validate())
	require.Equal(t, "!app [A] ★", j.Line(" [[★!app [A] ★!!]]  "))
	j.Left, j.Right = Trim{Mode: "space"}, Trim{Mode: "whitespace"}
	require.Equal(t, "\t hello  world", j.Line("  \t hello  world \t\u00a0"))
	j.Right = Trim{Mode: "custom", Characters: "\n"}
	require.Error(t, j.Validate())
	j.Right = Trim{Mode: "custom"}
	require.Error(t, j.Validate())
	j = testJob()
	before := day.Add(14 * time.Minute)
	require.Equal(t, []string{"2026-12-13", "2026-12-12"}, j.Dates(before))
	require.Equal(t, []string{"2026-12-14", "2026-12-13"}, j.Dates(before.Add(time.Minute)))
	j.EveryMinutes = 15
	require.Equal(t, []string{"2026-12-15", "2026-12-14", "2026-12-13"}, j.Dates(before))
	require.True(t, j.Slot(before).Equal(day))
	require.True(t, j.Slot(before.Add(time.Minute)).Equal(day.Add(15*time.Minute)))
	_, err = j.Day("2026-12-17", now)
	require.Error(t, err)
}

func TestTrimRecords(t *testing.T) {
	j := testJob()
	j.Left = Trim{Mode: "custom", Characters: "{"}
	_, err := j.Transform(`{"ok":true}`)
	require.ErrorContains(t, err, "structured")
	j.Pattern = "raw_{YYYYMMDD}.log"
	j.Left, j.Right = Trim{Mode: "custom", Characters: " \""}, Trim{Mode: "custom", Characters: " !\""}
	j.Codec = "CSV"
	var out strings.Builder
	n, err := j.copyRecords(&out, strings.NewReader("\"  hello! \"\r\n\" second \r\n line!!\"\n"))
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	require.Equal(t, "hello\nsecond \r\n line\n", out.String())
	j.Left, j.Right = Trim{Mode: "none"}, Trim{Mode: "none"}
	j.Pattern = "app_{YYYYMMDD}.{ext}"
	j.Codec = "TSV"
	out.Reset()
	line := "a\t\"a \"\"long\"\"\nline\"\r\n"
	n, err = j.copyRecords(&out, strings.NewReader(line))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, strings.ReplaceAll(line, "\r\n", "\n"), out.String())
	for _, invalid := range []string{"\"unclosed\n", "foo\tbar", strings.Repeat("x", maxRecord) + "\n", "a\t\xff\n"} {
		_, err = j.copyRecords(&out, strings.NewReader(invalid))
		require.Error(t, err)
	}
}

func dirs(t *testing.T) (string, string, func(string, string) string) {
	t.Helper()
	src, dst := t.TempDir(), t.TempDir()
	require.NoError(t, os.Chmod(dst, 0700))
	write := func(name, data string) string {
		t.Helper()
		file := filepath.Join(src, testJob().Directory, "2026/12", name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
		require.NoError(t, os.WriteFile(file, []byte(data), 0600))
		return file
	}
	return src, dst, write
}

func contents(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	return string(b)
}

func TestDailySyncLateRecordsAndExpiry(t *testing.T) {
	src, dst, write := dirs(t)
	j := testJob()
	j.Left, j.Right = Trim{Mode: "space"}, Trim{Mode: "space"}
	run := func() Result {
		t.Helper()
		res, err := j.Run(src, dst, "2026-12-15", now)
		require.NoError(t, err)
		return res
	}
	preflight, err := j.Run(src, dst, "", now)
	require.NoError(t, err)
	require.Equal(t, "Ready", preflight.Status)
	require.Equal(t, "No data", run().Status)
	write("14/16.jsonl", "excluded\n")
	first := write("14/17.jsonl", "  1  \n1\n")
	write("15/16.jsonl", "3\n")
	write("15/17.jsonl", "excluded\n")
	write("15/03.jsonl.partial", "excluded\n")
	write("15/03.tsv", "excluded\n")
	write("15/manual/01.jsonl", "excluded\n")
	res := run()
	require.Equal(t, "Published", res.Status)
	require.EqualValues(t, 3, res.Rows)
	require.EqualValues(t, 6, res.Bytes)
	file := filepath.Join(dst, "app_a_20261215.jsonl")
	require.Equal(t, "1\n1\n3\n", contents(t, file))
	require.Equal(t, "Unchanged", run().Status)
	require.Equal(t, "  1  \n1\n", contents(t, first))
	write("15/02.replay-"+strings.Repeat("a", 64)+".jsonl", "2\n")
	require.Equal(t, "Published", run().Status)
	require.Equal(t, "1\n1\n2\n3\n", contents(t, file))
	write("15/16.jsonl", "3\n4")
	_, err = j.Run(src, dst, "2026-12-15", now)
	require.ErrorContains(t, err, "incomplete")
	require.Equal(t, "1\n1\n2\n3\n", contents(t, file))
	write("15/16.jsonl", "3\n4\n")
	require.EqualValues(t, 5, run().Rows)
	require.NoError(t, os.Remove(first))
	_, err = j.Run(src, dst, "2026-12-15", now)
	require.ErrorContains(t, err, "expired")
	require.Equal(t, "1\n1\n2\n3\n4\n", contents(t, file))
}

func TestProtectDailyFileAndRecoverPending(t *testing.T) {
	src, dst, write := dirs(t)
	j := testJob()
	write("15/00.jsonl", "1\n")
	run := func() error { _, err := j.Run(src, dst, "2026-12-15", now); return err }
	require.NoError(t, run())
	file := filepath.Join(dst, "app_a_20261215.jsonl")
	meta := filepath.Join(dst, stateDir, filepath.Base(file)+".json")
	var m manifest
	require.NoError(t, json.Unmarshal([]byte(contents(t, meta)), &m))
	m.Pending, m.SHA256 = m.SHA256, ""
	b, err := json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(meta, b, 0600))
	require.NoError(t, run())
	require.Equal(t, "1\n", contents(t, file))
	j.Archive = "collector-b"
	require.ErrorContains(t, run(), "belongs to another")
	j = testJob()
	require.NoError(t, os.WriteFile(file, []byte("external change"), 0600))
	require.ErrorContains(t, run(), "changed outside")
	require.Equal(t, "external change", contents(t, file))
	require.NoError(t, os.Remove(meta))
	require.ErrorContains(t, run(), "unmanaged")
}

func TestRejectUnsafeLocations(t *testing.T) {
	src, dst, write := dirs(t)
	j := testJob()
	run := func() error { _, err := j.Run(src, dst, "2026-12-15", now); return err }
	require.NoError(t, os.Chmod(dst, 0755))
	require.ErrorContains(t, run(), "0700")
	require.NoError(t, os.Chmod(dst, 0700))
	extra := filepath.Join(dst, "unrelated")
	require.NoError(t, os.WriteFile(extra, nil, 0600))
	require.ErrorContains(t, run(), "empty")
	require.NoError(t, os.Remove(extra))
	seg := write("15/01.jsonl", "1\n")
	require.NoError(t, os.Symlink(seg, filepath.Join(filepath.Dir(seg), "02.jsonl")))
	require.ErrorContains(t, run(), "regular")
	require.NoFileExists(t, filepath.Join(dst, "app_a_20261215.jsonl"))
}

func TestSyncSucceedsWhileArchiveRootLockedByLogstore(t *testing.T) {
	src, dst, write := dirs(t)
	write("15/00.jsonl", "{\"ok\":true}\n")
	// Simulate HostWorker (logstore) holding LOCK_EX on the archive root directory.
	lockDir, err := os.Open(src)
	require.NoError(t, err)
	defer lockDir.Close()
	require.NoError(t, unix.Flock(int(lockDir.Fd()), unix.LOCK_EX|unix.LOCK_NB))
	defer unix.Flock(int(lockDir.Fd()), unix.LOCK_UN)

	j := testJob()
	res, err := j.Run(src, dst, "2026-12-15", now)
	require.NoError(t, err)
	require.Equal(t, "Published", res.Status)
	require.EqualValues(t, 1, res.Rows)
}

func TestRuleVersionConflictAndIntervalEmptyAt(t *testing.T) {
	src, dst, write := dirs(t)
	write("15/00.jsonl", "1\n")
	j := testJob()
	j.EveryMinutes = 15
	j.At = ""
	require.NoError(t, j.Validate())
	_, err := j.Run(src, dst, "2026-12-15", now)
	require.NoError(t, err)

	// Same rule bumped from v2 to v3 should return ErrRuleVersion.
	j.Directory = strings.TrimSuffix(j.Directory, "/v2") + "/v3"
	_, err = j.Run(src, dst, "2026-12-15", now)
	require.ErrorIs(t, err, ErrRuleVersion)

	// Daily schedule (EveryMinutes=0) still requires HH:MM in At.
	j.EveryMinutes = 0
	j.At = ""
	require.ErrorContains(t, j.Validate(), "HH:MM")
}

func TestDailyPlainLog(t *testing.T) {
	src, dst, write := dirs(t)
	j := testJob()
	j.Codec = "LOG"
	lines := "  unmatched \"\n\"literal quotes\"\n\n"
	replay := "Hà Nội\t\n"
	write("15/00.log", lines)
	write("15/01.replay-"+strings.Repeat("b", 64)+".log", replay)
	write("15/03.csv", "wrong format\n")
	write("15/04.log.partial", "incomplete")
	res, err := j.Run(src, dst, "2026-12-15", now)
	require.NoError(t, err)
	require.EqualValues(t, 4, res.Rows)
	require.Equal(t, lines+replay, contents(t, filepath.Join(dst, "app_a_20261215.log")))
	j.Pattern = "app_{YYYYMMDD}.csv"
	require.Error(t, j.Validate())
}

func TestDailySingleCellLog(t *testing.T) {
	for _, codec := range []string{"CSV", "TSV"} {
		t.Run(codec, func(t *testing.T) {
			j := testJob()
			j.Codec = codec
			j.Separator = ";"
			sep := ";"
			if codec == "TSV" {
				sep = "\t"
			}
			quoted := `"  IP ""server""` + sep + `OK "`
			decoded := `  IP "server"` + sep + `OK `
			multiple := `"first"` + sep + `"second"`
			for _, suffix := range []string{"{ext}", "txt", strings.ToLower(codec)} {
				j.Pattern = "a_{YYYYMMDD}." + suffix
				out, err := j.Transform(quoted)
				require.NoError(t, err)
				require.Equal(t, quoted, out)
			}
			j.Pattern = "a_{YYYYMMDD}.LoG"
			sample, err := j.Transform(quoted)
			require.NoError(t, err)
			require.Equal(t, decoded, sample)
			var out strings.Builder
			rows, err := j.copyRecords(&out, strings.NewReader(quoted+"\n"+multiple+"\n"+`"""literal"""`+"\n"))
			require.NoError(t, err)
			require.EqualValues(t, 3, rows)
			require.Equal(t, decoded+"\n"+multiple+"\n\"literal\"\n", out.String())
			j.Left = Trim{Mode: "space"}
			j.Right = Trim{Mode: "custom", Characters: " K"}
			sample, err = j.Transform(quoted)
			require.NoError(t, err)
			require.Equal(t, `IP "server"`+sep+"O", sample)
		})
	}
}
