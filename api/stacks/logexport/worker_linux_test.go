package logexport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/stretchr/testify/require"
)

const workerFile = testPrefix + testStack + "2025/03/06/02.jsonl"
const workerPolicy = `{"EnvironmentID":1,"QuotaMiB":1,"Destinations":{"` + testHost + `":1}}`

func workerWrite(w *StorageWorker, name, line string) int {
	response := httptest.NewRecorder()
	w.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/write/"+name, strings.NewReader(line)))
	return response.Code
}

func TestStorageWorkerQuotaRetention(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	open := func(remove bool) *StorageWorker {
		w, err := OpenStorageWorker(root, []byte(workerPolicy), remove)
		require.NoError(t, err)
		return w
	}
	w := open(false)
	_, err := OpenStorageWorker(root, []byte(workerPolicy), true)
	require.ErrorIs(t, err, ErrConflict)
	require.Equal(t, 204, workerWrite(w, workerFile, strings.Repeat("a", 1<<20-1)))
	require.Equal(t, 503, workerWrite(w, workerFile, "next"))
	file := filesystem.JoinPaths(root, workerFile)
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(file, old, old))
	w.Sweep(t.Context(), now)
	require.FileExists(t, file)
	require.Equal(t, 1, w.status.Retention[testHost].Continuous.Files)
	require.Zero(t, w.status.Retention[testHost].Removed.Files)
	w.Close()
	w = open(true)
	defer w.Close()
	require.Equal(t, 503, workerWrite(w, workerFile, "next"))
	w.Sweep(t.Context(), now)
	require.NoFileExists(t, file)
	require.EqualValues(t, 1<<20, w.status.Retention[testHost].Removed.Bytes)
	require.Equal(t, 204, workerWrite(w, workerFile, "retry"))
	w.Sweep(t.Context(), now)
	body, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "retry\n", string(body))
	rec := httptest.NewRecorder()
	w.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	var status WorkerStatus
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &status))
	require.Equal(t, int64(1<<20-6), status.RemainingBytes)
	require.EqualValues(t, 1, status.Deferred)
	require.EqualValues(t, 1, status.Written)
}

func TestStorageWorkerPlainLog(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	w, err := OpenStorageWorker(root, []byte(workerPolicy), true)
	require.NoError(t, err)
	defer w.Close()
	name := strings.TrimSuffix(workerFile, ".jsonl") + ".log"
	line := `Hà Nội "plain" log`
	require.Equal(t, 204, workerWrite(w, name, line))
	data, err := os.ReadFile(filesystem.JoinPaths(root, name))
	require.NoError(t, err)
	require.Equal(t, line+"\n", string(data))
	require.Equal(t, 400, workerWrite(w, name+".partial", line))
}

func TestStorageWorkerScope(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	for _, invalid := range []string{"{}", workerPolicy + "{}", strings.Replace(workerPolicy, "QuotaMiB", "Wrong", 1), strings.Replace(workerPolicy, `":1}}`, `":3651}}`, 1)} {
		_, err := OpenStorageWorker(root, []byte(invalid), true)
		require.ErrorIs(t, err, ErrInvalid)
	}
	w, err := OpenStorageWorker(root, []byte(workerPolicy), true)
	require.NoError(t, err)
	defer w.Close()
	for _, bad := range []string{"../" + workerFile, strings.Replace(workerFile, "env-1", "env-2", 1), testPrefix + testStack + testJob,
		strings.Replace(workerFile, "02.jsonl", "02.replay-"+strings.Repeat("a", 64)+".jsonl", 1),
		strings.Replace(workerFile, "03/06", "02/31", 1)} {
		require.Equal(t, 400, workerWrite(w, bad, "forbidden"), bad)
	}
	unknown := strings.Replace(workerFile, testHost, "12345678-1234-4321-8432-000000000000", 1)
	require.Equal(t, 503, workerWrite(w, unknown, "new destination"))
	other := t.TempDir()
	require.NoError(t, os.Symlink(other, filesystem.JoinPaths(root, "env-1")))
	require.Equal(t, 503, workerWrite(w, workerFile, "forbidden"))
	files, err := os.ReadDir(other)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestStorageWorkerManagedRetention(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	open := func() *StorageWorker {
		w, err := OpenStorageWorker(root, []byte(workerPolicy), true)
		require.NoError(t, err)
		return w
	}
	w := open()
	change := WorkerChange{EnvironmentID: 1, DestinationID: testHost, Days: 2}
	post := func(expected int) WorkerResult {
		body, err := json.Marshal(change)
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/retention", strings.NewReader(string(body))))
		require.Equal(t, expected, rec.Code)
		var result WorkerResult
		if expected == 200 {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
		}
		return result
	}
	post(403)
	w.EnableRetentionManagement()
	require.Equal(t, 204, workerWrite(w, workerFile, "line"))
	file := filesystem.JoinPaths(root, workerFile)
	now := time.Now()
	old := now.AddDate(0, 0, -4)
	require.NoError(t, os.Chtimes(file, old, old))
	change.EnvironmentID = 2
	post(400)
	change.EnvironmentID = 1
	change.Days = 3651
	post(400)
	change.Days = 2
	preview := post(200)
	require.Equal(t, 1, preview.Report.Continuous.Files)
	require.FileExists(t, file)
	change.PreviewID = preview.PreviewID
	change.Confirm = true
	change.Days = 3
	post(409)
	change.Days = 2
	require.True(t, post(200).Applied)
	post(409)
	require.FileExists(t, file)
	w.Close()
	w = open()
	require.False(t, w.status.ManageRetention)
	require.Equal(t, 2, w.policy.Destinations[testHost])
	w.EnableRetentionManagement()
	defer w.Close()
	require.Equal(t, 2, w.policy.Destinations[testHost])
	w.Sweep(t.Context(), now)
	require.NoFileExists(t, file)
	change = WorkerChange{EnvironmentID: 1, DestinationID: testHost, Days: 0}
	preview = post(200)
	change.PreviewID = preview.PreviewID
	change.Confirm = true
	expired := w.previews[testHost]
	expired.until = now.Add(-time.Minute)
	w.previews[testHost] = expired
	post(409)
	change.PreviewID = ""
	change.Confirm = false
	preview = post(200)
	change.PreviewID = preview.PreviewID
	change.Confirm = true
	require.True(t, post(200).Applied)
	require.Equal(t, 204, workerWrite(w, workerFile, "line"))
	w.Sweep(t.Context(), now.AddDate(0, 0, 20))
	require.FileExists(t, file)
}

func TestReviewRetentionSyncError(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	w, err := OpenStorageWorker(root, []byte(workerPolicy), true)
	require.NoError(t, err)
	w.EnableRetentionManagement()
	require.NoError(t, w.saveDays(testHost, 30))
	require.Equal(t, 204, workerWrite(w, workerFile, "test"))
	now := time.Now().UTC()
	then := now.AddDate(0, 0, -6)
	file := filesystem.JoinPaths(root, workerFile)
	require.NoError(t, os.Chtimes(file, then, then))
	change := WorkerChange{EnvironmentID: 1, DestinationID: testHost, Days: 1}
	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		b, err := json.Marshal(change)
		require.NoError(t, err)
		w.ServeHTTP(rec, httptest.NewRequest("POST", "/retention", strings.NewReader(string(b))))
		return rec
	}
	var preview WorkerResult
	require.NoError(t, json.Unmarshal(post().Body.Bytes(), &preview))
	change.PreviewID, change.Confirm = preview.PreviewID, true
	// Fail the final fsync after rename. A restart will see the new JSON
	// and the durable pending marker and must refuse destructive recovery.
	calls := 0
	w.syncDirectory = func() error {
		calls++
		if calls == 2 {
			return ErrStorage
		}
		return w.lock.Sync()
	}
	res := post()
	require.Equal(t, 2, calls)
	raw, err := os.ReadFile(filesystem.JoinPaths(root, retentionFile))
	require.NoError(t, err)
	var renamed WorkerPolicy
	require.NoError(t, json.Unmarshal(raw, &renamed))
	require.Equal(t, 1, renamed.Destinations[testHost])
	require.Equal(t, 500, res.Code)
	w.Sweep(t.Context(), now)
	t.Logf("confirm HTTP=%d, days=%d, removed=%d", res.Code, w.policy.Destinations[testHost], w.status.Retention[testHost].Removed.Files)
	require.FileExists(t, file)
	require.Equal(t, 30, w.policy.Destinations[testHost])
	require.False(t, w.status.DeleteExpired)
	w.Close()
	_, err = OpenStorageWorker(root, []byte(workerPolicy), true)
	require.ErrorContains(t, err, "incomplete retention change")
}

func TestReviewQuotaMetadata(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	w, err := OpenStorageWorker(root, []byte(workerPolicy), false)
	require.NoError(t, err)
	defer w.Close()
	require.Equal(t, 204, workerWrite(w, workerFile, strings.Repeat("a", 1<<20-1)))
	require.Zero(t, w.host.RemainingBytes())
	require.ErrorIs(t, w.saveDays(testHost, 2), ErrLimit)
	require.NoFileExists(t, filesystem.JoinPaths(root, retentionFile))
	require.Equal(t, 1, w.policy.Destinations[testHost])
}

func TestRetentionReserveAllowsEditsAtCapacity(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	w, err := OpenStorageWorker(root, []byte(workerPolicy), true)
	require.NoError(t, err)
	defer w.Close()
	w.EnableRetentionManagement()
	require.Equal(t, 204, workerWrite(w, workerFile, strings.Repeat("a", (1<<20)-retentionReserve-1)))
	require.Equal(t, 503, workerWrite(w, workerFile, "extra"))
	require.NoError(t, w.saveDays(testHost, 30))
	require.NoError(t, w.saveDays(testHost, 0))
	require.Positive(t, w.host.RemainingBytes())
}
