// Package runs records bounded, structured Compose deployment events. Never store
// command output, repository URLs, env values or raw errors in the journal.
package runs

import (
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/rs/zerolog/log"
)

const Bucket = "gitDeploymentRuns"
const limit = 100

type Event struct {
	CorrelationID              string `json:",omitempty"`
	actor, initiator, executor audit.Actor
	origin                     string
	ID                         string
	Trigger                    string
	Actor                      string
	Status                     string
	Reason                     string
	Commit                     string
	Ref                        string
	SourceID                   portainer.SourceID
	CI                         *BuildInfo `json:",omitempty"`
	EndorsedBy                 string     `json:",omitempty"`
	Promotion                  *Promotion `json:",omitempty"`
	Started                    int64
	Finished                   int64
}

type Journal struct {
	Events       []Event
	LastSuccess  *Event
	LastAttempt  *Event
	LastDetected *Event
	Pending      *Candidate
}

type Candidate struct {
	CorrelationID string
	InitiatedBy   audit.Actor
	ID            string
	Commit        string
	Fingerprint   string
	EndorserID    portainer.UserID
	EndorsedBy    string
	PromotionRun  string
	Expires       int64
}

func key(s *portainer.Stack) []byte {
	return []byte(fmt.Sprintf("%d/%d/%d/%d", s.EndpointID, s.ID, s.WorkflowID, s.CreationDate))
}

func read(tx portainer.Transaction, s *portainer.Stack) (Journal, error) {
	var j Journal
	err := tx.GetObject(Bucket, key(s), &j)
	if dataservices.IsErrObjectNotFound(err) {
		return Journal{}, nil
	}
	return j, err
}

func Read(db dataservices.DataStore, s *portainer.Stack) (j Journal, err error) {
	err = db.Connection().ViewTx(func(tx portainer.Transaction) error {
		var e error
		j, e = read(tx, s)
		return e
	})
	return
}

func Update(db dataservices.DataStore, s *portainer.Stack, f func(*Journal) error) error {
	// Audit only the committed transition, including approvals that write
	// directly through Update. Coalesced polls retain their old ID.
	var transition *Event
	err := db.Connection().UpdateTx(func(tx portainer.Transaction) error {
		j, err := read(tx, s)
		if err != nil {
			return err
		}
		var oldID, oldStatus string
		if len(j.Events) > 0 {
			oldID, oldStatus = j.Events[0].ID, j.Events[0].Status
		}
		if err = f(&j); err != nil {
			return err
		}
		if len(j.Events) > 0 && (oldID != j.Events[0].ID || oldStatus != j.Events[0].Status) {
			transition = &j.Events[0]
		}
		return tx.UpdateObject(Bucket, key(s), &j)
	})
	if err == nil && transition != nil && transition.Status != "configured" && audit.EnabledFor("deployment") &&
		!(transition.Trigger == "schedule" && transition.Status == "skipped") {
		audit.Record(transition.operation(s))
	}
	return err
}

func Delete(db dataservices.DataStore, s *portainer.Stack) error {
	if s == nil || s.Type != portainer.DockerComposeStack {
		return nil
	}
	return db.Connection().UpdateTx(func(tx portainer.Transaction) error {
		err := tx.DeleteObject(Bucket, key(s))
		if dataservices.IsErrObjectNotFound(err) {
			return nil
		}
		return err
	})
}

func New(trigger, actor string) Event {
	return Event{ID: uuid.NewString(), Trigger: trigger, Actor: actor, Started: time.Now().Unix(), Status: "running"}
}

func (j *Journal) Put(e Event) {
	if e.Status != "running" {
		e.Finished = time.Now().Unix()
	}
	if len(j.Events) > 0 && (e.Status == "skipped" || e.Status == "detected") {
		top := j.Events[0]
		if top.ID != e.ID && top.Trigger == e.Trigger && top.Actor == e.Actor && top.Status == e.Status &&
			top.Reason == e.Reason && top.Commit == e.Commit && top.Ref == e.Ref && top.SourceID == e.SourceID {
			j.Events[0].Finished = e.Finished
			if e.Commit != "" && (e.Status != "skipped" || j.LastDetected == nil || j.LastDetected.Commit != e.Commit) {
				updated := j.Events[0]
				j.LastDetected = &updated
			}
			return
		}
	}
	for i, old := range j.Events {
		if old.ID == e.ID {
			j.Events = append(j.Events[:i], j.Events[i+1:]...)
			break
		}
	}
	j.Events = append([]Event{e}, j.Events...)
	if len(j.Events) > limit {
		j.Events = j.Events[:limit]
	}
	if e.Commit != "" && (e.Status != "skipped" || j.LastDetected == nil || j.LastDetected.Commit != e.Commit) {
		j.LastDetected = &e
	}
	if e.Status == "success" {
		j.LastSuccess = &e
	}
	if e.Status == "success" || e.Status == "failed" || e.Status == "running" || (j.LastAttempt != nil && j.LastAttempt.ID == e.ID) {
		j.LastAttempt = &e
	}
}

func Record(db dataservices.DataStore, s *portainer.Stack, e Event, status, reason string) {
	if s.Type != portainer.DockerComposeStack {
		return
	}
	e.Status, e.Reason = status, reason
	if err := Update(db, s, func(j *Journal) error { j.Put(e); return nil }); err != nil {
		log.Error().Err(err).Int("stack_id", int(s.ID)).Msg("Unable to record deployment operation")
	}
}

// Lock serializes HTTP mutations, scheduled updates and webhook workers.
var locks = make(map[portainer.StackID]*entry)

type entry struct {
	mu   sync.Mutex
	refs int
}

var guard sync.Mutex

func Lock(id portainer.StackID) func() {
	l := retain(id)
	l.mu.Lock()
	return func() { l.mu.Unlock(); release(id, l) }
}

// TryLock avoids waiting on another stack while holding the target lock.
func TryLock(id portainer.StackID) (func(), bool) {
	l := retain(id)
	if !l.mu.TryLock() {
		release(id, l)
		return nil, false
	}
	return func() { l.mu.Unlock(); release(id, l) }, true
}

func retain(id portainer.StackID) *entry {
	guard.Lock()
	l := locks[id]
	if l == nil {
		l = &entry{}
		locks[id] = l
	}
	l.refs++
	guard.Unlock()
	return l
}
func release(id portainer.StackID, l *entry) {
	guard.Lock()
	defer guard.Unlock()
	l.refs--
	if l.refs == 0 {
		delete(locks, id)
	}
}

// Recover runs once before the API accepts requests. Never resume an interrupted
// deployment automatically, as Compose may have already changed containers.
func Recover(db dataservices.DataStore) error {
	stacks, err := db.Stack().ReadAll(func(s portainer.Stack) bool { return s.Type == portainer.DockerComposeStack })
	if err != nil {
		return err
	}
	for _, s := range stacks {
		j, err := Read(db, &s)
		if err != nil {
			log.Warn().Err(err).Int("stack_id", int(s.ID)).Msg("Unable to read deployment journal during recovery")
			continue
		}
		if j.LastAttempt != nil && j.LastAttempt.Status == "running" {
			Record(db, &s, *j.LastAttempt, "failed", "Deployment interrupted by restart. Inspect running services.")
		}
	}
	return nil
}
