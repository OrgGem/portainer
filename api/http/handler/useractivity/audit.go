package useractivity

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/mux"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/authlog"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/http/security"
)

const policyBucket = "advancedAudit"

// authReserveMiB is the free space below which sign-in records stop being saved.
const authReserveMiB = 64

var policyKey = []byte("settings")

type auditAPI struct {
	journal         *audit.Store
	db              portainer.Connection
	auth            *authlog.Store
	forward         *audit.Forwarder
	update          sync.Mutex
	key             []byte
	read, csv, test chan struct{}
	previews        map[string]time.Time
	minimum         *atomic.Int64
}

func policy(db portainer.Connection) (audit.Settings, error) {
	if err := db.SetServiceName(policyBucket); err != nil {
		return audit.Settings{}, err
	}
	var c audit.Settings
	if err := db.GetObject(policyBucket, policyKey, &c); dataservices.IsErrObjectNotFound(err) {
		return audit.Defaults(), nil
	} else if err != nil || !c.Valid() {
		return audit.Settings{}, errors.New("invalid audit policy")
	}
	return c, nil
}

// Start initializes the saved retention policy before authentication performs
// its first cleanup. Unavailable audit storage must not block server startup.
func Start(ctx context.Context, dir string, b security.BouncerService, store dataservices.DataStore) (*Handler, func()) {
	db := store.Connection()
	c, err := policy(db)
	var minimum atomic.Int64
	minimum.Store(max(1024, c.MinFreeMiB))
	// Sign-in records are small and are the first thing needed after an
	// incident, so the space reserve of the advanced audit does not apply.
	var writable atomic.Bool
	writable.Store(true)
	auth := authlog.NewWithRetention(dir, c.AuthenticationDays, writable.Load)
	check := func() {
		full := audit.DiskNearlyFull(filesystem.JoinPaths(dir, "logs", "authentication"), authReserveMiB)
		if writable.Swap(!full) && full {
			slog.Warn("disk is almost full, sign-in records are not being saved", "requiredFreeMiB", authReserveMiB)
		}
	}
	check()
	go func() {
		timer := time.NewTicker(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				check()
			}
		}
	}()
	auth.Start(ctx)
	h := NewHandler(b, store, auth)
	a := &auditAPI{db: db, auth: auth, minimum: &minimum, key: []byte(audit.NewID()), read: make(chan struct{}, 2), csv: make(chan struct{}, 1), test: make(chan struct{}, 1), previews: map[string]time.Time{}}
	h.addAudit(b, a)
	path := filepath.Join(dir, "logs", "audit")
	if err == nil {
		a.journal, err = audit.Open(ctx, path, c, auth)
	}
	if err != nil {
		slog.Warn("advanced audit unavailable; verify settings and journal permissions")
		return h, func() {}
	}
	a.forward = audit.NewForwarder(path, a.journal)
	a.forward.SetCollectorCheck(CheckAuditCollector(store))
	if len(c.Destinations) > 0 {
		a.forward.Apply(c.Destinations)
	}
	a.forward.Start(ctx)
	audit.Activate(a.journal)
	return h, func() { a.forward.Stop(); a.journal.Close() }
}

func fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}
func answer(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
func body(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, 400, "Invalid audit request")
		return false
	}
	return true
}
func acquire(w http.ResponseWriter, slot chan struct{}) bool {
	select {
	case slot <- struct{}{}:
		return true
	default:
		w.Header().Set("Retry-After", "5")
		fail(w, 429, "Audit task limit reached")
		return false
	}
}
func admin(r *http.Request) audit.Actor {
	t, err := security.RetrieveTokenData(r)
	if err != nil || t == nil {
		return audit.Actor{Type: "unknown"}
	}
	kind := "user"
	if r.Header.Get("X-API-Key") != "" {
		kind = "api_token"
	}
	return audit.Actor{Type: kind, ID: int(t.ID), Name: t.Username}
}
func (a *auditAPI) signature(values ...any) string {
	mac := hmac.New(sha256.New, a.key)
	_ = json.NewEncoder(mac).Encode(values)
	return hex.EncodeToString(mac.Sum(nil))
}

// Keep a bounded set of one-use, principal- and revision-bound previews.
func (a *auditAPI) confirm(user audit.Actor, scope any, token string) (string, bool) {
	now := time.Now()
	for k, expiry := range a.previews {
		if !expiry.After(now) {
			delete(a.previews, k)
		}
	}
	if token == "" {
		if len(a.previews) >= 64 {
			clear(a.previews)
		}
		nonce := audit.NewID()
		a.previews[a.signature(user, scope, nonce)] = now.Add(5 * time.Minute)
		return nonce, false
	}
	k := a.signature(user, scope, token)
	_, ok := a.previews[k]
	delete(a.previews, k)
	return "", ok
}

type updatePayload struct {
	audit.Settings
	PreviewToken string `json:"previewToken,omitempty"`
}

func (a *auditAPI) settings(w http.ResponseWriter, r *http.Request, path string) {
	if r.Method == "GET" {
		answer(w, a.journal.Settings())
		return
	}
	var req updatePayload
	if !body(w, r, &req) {
		return
	}
	a.update.Lock()
	defer a.update.Unlock()
	old, c := a.journal.Settings(), req.Settings
	if c.Version != old.Version {
		fail(w, 409, "Audit settings changed. Reload before saving.")
		return
	}
	if !c.Valid() {
		fail(w, 400, "Invalid retention, quota or capture policy")
		return
	}
	c.StartedAt = old.StartedAt
	if !reflect.DeepEqual(old.Destinations, c.Destinations) {
		if err := a.forward.Validate(c.Destinations); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	if path == "retention/preview" || old.ActivityDays > c.ActivityDays || old.AuthenticationDays > c.AuthenticationDays || old.QuotaMiB > c.QuotaMiB {
		p, err := a.journal.Preview(c, a.forward.Checkpoint)
		if err != nil {
			fail(w, 503, "Cannot verify cleanup scope")
			return
		}
		scope := []any{c, p.Fingerprint, p.Bytes}
		if path == "retention/preview" {
			p.Token, _ = a.confirm(admin(r), scope, "")
			answer(w, p)
			return
		}
		if _, ok := a.confirm(admin(r), scope, req.PreviewToken); !ok {
			fail(w, 409, "Preview cleanup again before applying these settings")
			return
		}
	}
	if c.Enabled && c.StartedAt == 0 {
		c.StartedAt = time.Now().Unix()
	}
	c.Version++
	if err := a.db.UpdateObject(policyBucket, policyKey, &c); err != nil {
		fail(w, 503, "Could not persist audit settings")
		return
	}
	changes := map[string]audit.Change{}
	add := func(name string, v1, v2 any) {
		if !reflect.DeepEqual(v1, v2) {
			changes[name] = audit.Change{Before: fmt.Sprint(v1), After: fmt.Sprint(v2)}
		}
	}
	add("capture", old.Enabled, c.Enabled)
	add("activityDays", old.ActivityDays, c.ActivityDays)
	add("authenticationDays", old.AuthenticationDays, c.AuthenticationDays)
	add("quotaMiB", old.QuotaMiB, c.QuotaMiB)
	add("minFreeMiB", old.MinFreeMiB, c.MinFreeMiB)
	add("categories", strings.Join(old.Categories, ", "), strings.Join(c.Categories, ", "))
	if !reflect.DeepEqual(c.Destinations, old.Destinations) {
		changes["destinations"] = audit.Change{After: "changed"}
	}
	e := audit.Event{Category: "audit", Action: "audit.settings.update", Actor: admin(r), Result: "succeeded", Changes: changes, TargetType: "audit", Revision: fmt.Sprint(c.Version)}
	if old.Enabled && !c.Enabled {
		a.journal.Record(e)
	}
	a.minimum.Store(c.MinFreeMiB)
	a.journal.Apply(c)
	if c.Enabled {
		a.journal.Record(e)
	}
	if !reflect.DeepEqual(c.Destinations, old.Destinations) {
		a.forward.Apply(c.Destinations)
	}
	if old.AuthenticationDays != c.AuthenticationDays {
		if err := a.auth.SetRetention(c.AuthenticationDays); err != nil {
			slog.Warn("authentication log cleanup incomplete")
		}
	}
	answer(w, c)
}

type replayRequest struct {
	ID    string `json:"id"`
	From  int64  `json:"from"`
	To    int64  `json:"to"`
	Token string `json:"token,omitempty"`
}

func (a *auditAPI) vector(w http.ResponseWriter, r *http.Request, path string) {
	id := mux.Vars(r)["id"]
	switch path {
	case "jobs/{id}":
		v, err := a.forward.Job(id)
		if err != nil {
			fail(w, 404, "Replay job not found")
			return
		}
		answer(w, v)
	case "jobs/{id}/cancel":
		if err := a.forward.Cancel(id); err != nil {
			fail(w, 409, "Cannot cancel this job")
			return
		}
		a.journal.Record(audit.Event{Actor: admin(r), Category: "audit", Action: "audit.replay.cancel", TargetID: id, Result: "accepted"})
		answer(w, struct{}{})
	case "vector/test":
		var d audit.Destination
		if !body(w, r, &d) || !acquire(w, a.test) {
			return
		}
		defer func() { <-a.test }()
		result, err := a.forward.Test(r.Context(), d)
		e := audit.Event{Actor: admin(r), Category: "audit", Action: "audit.vector.test", Result: "failed"}
		if err != nil {
			a.journal.Record(e)
			fail(w, 400, err.Error())
			return
		}
		e.Result = "succeeded"
		a.journal.Record(e)
		answer(w, result)
	default:
		var data replayRequest
		if !body(w, r, &data) {
			return
		}
		if data.From <= 0 || data.To <= data.From || data.To-data.From > 31*86400 || data.To > time.Now().Unix()+60 {
			fail(w, 400, "Choose a valid replay range of up to 31 days")
			return
		}
		a.update.Lock()
		defer a.update.Unlock()
		c := a.journal.Settings()
		scope := []any{"replay", data.ID, c.Version, data.From, data.To}
		if path == "vector/replay/preview" {
			var d *audit.Destination
			for i := range c.Destinations {
				if c.Destinations[i].ID == data.ID && c.Destinations[i].Enabled {
					d = &c.Destinations[i]
				}
			}
			if d == nil {
				fail(w, 409, "Enable this destination first")
				return
			}
			estimate := a.journal.Estimate(data.From, data.To, d.Authentication)
			estimate.Token, _ = a.confirm(admin(r), scope, "")
			answer(w, estimate)
			return
		}
		if _, ok := a.confirm(admin(r), scope, data.Token); !ok {
			fail(w, 409, "Preview this replay again")
			return
		}
		v, err := a.forward.Replay(data.ID, data.From, data.To)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		a.journal.Record(audit.Event{Actor: admin(r), Category: "audit", Action: "audit.vector.replay", Result: "accepted", TargetID: data.ID, RunID: v.ID})
		answer(w, v)
	}
}
