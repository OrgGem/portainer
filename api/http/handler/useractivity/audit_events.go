package useractivity

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/portainer/portainer/api/audit"
)

func auditFilter(v url.Values) (audit.Filter, int, error) {
	q := audit.Filter{Source: v.Get("source"), Q: v.Get("q"), Actor: v.Get("actor"), ActorType: v.Get("actorType"), ContainerID: v.Get("containerId"), Category: v.Get("category"), Action: v.Get("action"), Result: v.Get("result"), CorrelationID: v.Get("correlationId"), Origin: v.Get("origin"), Method: v.Get("method")}
	if q.Source == "" {
		q.Source = "activity"
	}
	if q.Source != "activity" && q.Source != "authentication" {
		return q, 0, errQuery
	}
	for k, values := range v {
		if len(values) != 1 || len(values[0]) > 256 || strings.ContainsRune(values[0], 0) {
			return q, 0, errQuery
		}
		switch k {
		case "source", "q", "actor", "actorType", "actorId", "environmentId", "stackId", "containerId", "category", "action", "result", "correlationId", "origin", "method", "from", "to", "limit", "cursor", "snapshot":
		default:
			return q, 0, errQuery
		}
	}
	limit := 25
	for k, dst := range map[string]*int{"actorId": &q.ActorID, "environmentId": &q.EnvironmentID, "stackId": &q.StackID, "limit": &limit} {
		if v.Has(k) {
			n, err := strconv.Atoi(v.Get(k))
			if err != nil || n <= 0 {
				return q, 0, errQuery
			}
			*dst = n
		}
	}
	q.To = (time.Now().Unix()/86400 + 1) * 86400
	if v.Has("to") {
		n, err := strconv.ParseInt(v.Get("to"), 10, 64)
		if err != nil {
			return q, 0, errQuery
		}
		q.To = n
	}
	q.From = q.To - 7*86400
	if v.Has("from") {
		n, err := strconv.ParseInt(v.Get("from"), 10, 64)
		if err != nil {
			return q, 0, errQuery
		}
		q.From = n
	}
	if q.From < 0 || q.To <= q.From || q.To-q.From > 31*86400 || q.To > 253402300799 || limit > 100 {
		return q, 0, errQuery
	}
	return q, limit, nil
}

func (a *auditAPI) stamp(value uint64, scope any) string {
	return fmt.Sprintf("%d.%s", value, a.signature(value, scope))
}
func (a *auditAPI) resolve(token string, scope any) (uint64, bool) {
	n, _, _ := strings.Cut(token, ".")
	value, err := strconv.ParseUint(n, 10, 64)
	return value, err == nil && token == a.stamp(value, scope)
}

func (a *auditAPI) events(w http.ResponseWriter, r *http.Request, path string) {
	v := r.URL.Query()
	q, limit, err := auditFilter(v)
	if err != nil {
		fail(w, 400, "Invalid filter or date range (maximum 31 days)")
		return
	}
	slot := a.read
	export := path == "events.csv"
	if export {
		slot = a.csv
	}
	if !acquire(w, slot) {
		return
	}
	defer func() { <-slot }()
	if id := mux.Vars(r)["id"]; id != "" {
		if len(id) > 128 {
			fail(w, 400, "Invalid event ID")
			return
		}
		// The UTC day bounds an authentication lookup. Legacy IDs may lack a date.
		q = audit.Filter{Source: q.Source, ID: id}
		limit = 1
	}
	tail := a.journal.Tail(q.Source)
	generation := a.journal.Generation(q.Source)
	scope := []any{admin(r), q, generation}
	snap := a.stamp(tail, scope)
	if v.Get("snapshot") != "" {
		var ok bool
		snap = v.Get("snapshot")
		n, ok := a.resolve(snap, scope)
		if !ok || n > tail {
			fail(w, 409, "Refresh the expired audit snapshot")
			return
		}
		tail = n
	}
	if cursor := v.Get("cursor"); cursor != "" {
		n, ok := a.resolve(cursor, snap)
		if !ok || n > tail {
			fail(w, 409, "Refresh the expired audit cursor")
			return
		}
		tail = n
	}
	if export {
		a.export(w, r, q, tail, generation)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	page, err := a.journal.Query(ctx, q, tail, limit)
	if a.journal.Generation(q.Source) != generation {
		fail(w, 409, "Log retention changed. Refresh the snapshot.")
		return
	}
	if err != nil {
		fail(w, 503, "Audit source is unavailable or busy")
		return
	}
	if q.ID != "" {
		if len(page.Items) == 0 {
			fail(w, 404, "Event unavailable or expired")
			return
		}
		answer(w, page.Items[0])
		return
	}
	page.Snapshot = snap
	if page.Next > 0 {
		page.NextCursor = a.stamp(page.Next, snap)
	}
	answer(w, page)
}

func (a *auditAPI) export(w http.ResponseWriter, r *http.Request, q audit.Filter, tail, generation uint64) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	outcome := audit.Event{Category: "audit", Actor: admin(r), Action: "audit.csv.export", Result: "failed", TargetType: q.Source}
	defer func() { a.journal.Record(outcome) }()
	if !audit.SpaceOK(os.TempDir(), a.minimum.Load()+50) {
		fail(w, 503, "Insufficient temporary storage")
		return
	}
	f, err := os.CreateTemp("", "audit-*.csv")
	if err != nil {
		fail(w, 503, "Temporary storage unavailable")
		return
	}
	if err := os.Remove(f.Name()); err != nil {
		defer os.Remove(f.Name())
	}
	defer f.Close()
	if _, err = f.Write([]byte{0xef, 0xbb, 0xbf}); err != nil {
		fail(w, 503, "CSV write failed")
		return
	}
	writer := csv.NewWriter(f)
	writer.UseCRLF = true
	_ = writer.Write([]string{"Event ID", "Time UTC", "Actor type", "Actor", "Method", "Origin", "Environment ID", "Stack ID", "Container ID", "Category", "Action", "Target type", "Target ID", "Target name", "Result", "Reason", "HTTP status", "Correlation ID", "Run ID", "Changes"})
	count := 0
	for tail > 0 {
		if a.journal.Generation(q.Source) != generation {
			fail(w, 409, "Log retention changed during export")
			return
		}
		page, err := a.journal.Query(ctx, q, tail, 100)
		if err != nil || !page.SourceStatus.Available || page.SourceStatus.Partial || ctx.Err() != nil {
			fail(w, 409, "Audit source incomplete or busy. Narrow the selected range.")
			return
		}
		for _, e := range page.Items {
			changes, _ := json.Marshal(e.Changes)
			row := []string{e.ID, isoTime(e.Timestamp), e.Actor.Type, e.Actor.Name, e.Method, e.Origin, strconv.Itoa(e.EnvironmentID), strconv.Itoa(e.StackID), e.ContainerID, e.Category, e.Action, e.TargetType, e.TargetID, e.TargetName, e.Result, e.ReasonCode, strconv.Itoa(e.StatusCode), e.CorrelationID, e.RunID, string(changes)}
			for j := range row {
				row[j] = csvSafe(row[j])
			}
			if writer.Write(row) != nil {
				fail(w, 503, "CSV write failed")
				return
			}
			count++
		}
		writer.Flush()
		size, err := f.Seek(0, io.SeekCurrent)
		if err != nil || writer.Error() != nil {
			fail(w, 503, "CSV write failed")
			return
		}
		if size > 50*audit.MiB || count > 50000 || page.Next >= tail {
			fail(w, 400, "Narrow the selected range for CSV export")
			return
		}
		tail = page.Next
	}
	writer.Flush()
	if _, err = f.Seek(0, io.SeekStart); err != nil || writer.Error() != nil {
		fail(w, 503, "CSV write failed")
		return
	}
	if ctx.Err() != nil || a.journal.Generation(q.Source) != generation {
		fail(w, 409, "Log snapshot expired")
		return
	}
	controller := http.NewResponseController(w)
	deadline, _ := ctx.Deadline()
	if controller.SetWriteDeadline(deadline) == nil {
		defer controller.SetWriteDeadline(time.Time{})
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit-events.csv"`)
	if _, err = io.Copy(w, f); err == nil {
		outcome.Result = "succeeded"
	}
	outcome.Changes = map[string]audit.Change{"rows": {After: strconv.Itoa(count)}, "range": {Before: isoTime(q.From), After: isoTime(q.To)}}
}
