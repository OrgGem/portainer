package logexport

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/segmentio/encoding/json"
)

// Only an operator-enabled worker accepts edits. The operator owns the
// allowlist, quota and delete switch. An edit changes days for one UUID.
const retentionFile = ".portainer-retention.json"

type retentionPreview struct {
	id     string
	days   int
	until  time.Time
	report RetentionReport
}

// Disabling editing must not restore a shorter TTL on restart. Only the
// host allowlist can add a destination. Ignore overrides for retired IDs.
func (w *StorageWorker) loadOverrides() error {
	root := w.host.root
	info, err := root.Lstat(retentionFile)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() > 65536 {
			return ErrStorage
		}
		raw, err := root.ReadFile(retentionFile)
		if err != nil {
			return err
		}
		var saved WorkerPolicy
		if json.Unmarshal(raw, &saved) != nil || saved.EnvironmentID != w.EnvironmentID() || saved.Destinations == nil {
			return ErrInvalid
		}
		for id, days := range saved.Destinations {
			if !destinationID.MatchString(id) || days < 0 || days > 3650 {
				return ErrInvalid
			}
			if _, ok := w.policy.Destinations[id]; ok {
				w.policy.Destinations[id] = days
				w.overrides[id] = days
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (w *StorageWorker) EnableRetentionManagement() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.previews = make(map[string]retentionPreview)
	w.status.ManageRetention = true
}

func (w *StorageWorker) saveDays(id string, days int) error {
	overrides := maps.Clone(w.overrides)
	overrides[id] = days
	body, err := json.Marshal(WorkerPolicy{EnvironmentID: w.EnvironmentID(), Destinations: overrides})
	if err != nil {
		return err
	}
	root := w.host.root
	tmp := retentionFile + "." + uuid.NewString()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	if _, err = f.Write(body); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || root.Rename(tmp, retentionFile) != nil {
		return ErrStorage
	}
	w.overrides = overrides
	w.policy.Destinations[id] = days
	delete(w.status.Retention, id)
	w.host.measure()
	return w.lock.Sync()
}

func (w *StorageWorker) retentionChange(out http.ResponseWriter, r *http.Request) {
	var req WorkerChange
	body, err := io.ReadAll(http.MaxBytesReader(out, r.Body, 2048))
	if err != nil || json.Unmarshal(body, &req) != nil || req.EnvironmentID != w.EnvironmentID() || req.Days < 0 || req.Days > 3650 ||
		req.Confirm != (req.PreviewID != "") {
		out.WriteHeader(http.StatusBadRequest)
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	id := req.DestinationID
	if _, ok := w.policy.Destinations[id]; !ok || !w.status.ManageRetention {
		out.WriteHeader(http.StatusForbidden)
		return
	}
	now := time.Now()
	result := WorkerResult{}
	if req.Confirm {
		p, ok := w.previews[id]
		if !ok || p.days != req.Days || p.id != req.PreviewID || !now.Before(p.until) || r.Context().Err() != nil {
			out.WriteHeader(http.StatusConflict)
			return
		}
		delete(w.previews, id)
		if w.saveDays(id, req.Days) != nil {
			out.WriteHeader(http.StatusInternalServerError)
			return
		}
		result.Applied = true
		result.Report = p.report
	} else {
		report := RetentionReport{CheckedAt: now.Unix()}
		if req.Days > 0 {
			report, err = w.host.Retain(r.Context(), w.EnvironmentID(), id, RetentionPolicy{ContinuousDays: req.Days}, now, false)
			if err != nil || report.Failed != 0 {
				out.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		result.PreviewID = uuid.NewString()
		result.Report = report
		w.previews[id] = retentionPreview{id: result.PreviewID, days: req.Days, until: time.Now().Add(5 * time.Minute), report: report}
	}
	out.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(out).Encode(result)
}
