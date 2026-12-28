// Package audit records bounded, structured control-plane events. It never
// records request bodies, Docker output, headers, or raw error messages.
package audit

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type Actor struct {
	Type string `json:"type"`
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type Change struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

type Event struct {
	ID                    string            `json:"id"`
	SchemaVersion         int               `json:"schemaVersion"`
	Timestamp             int64             `json:"timestamp"`
	RecordedAt            int64             `json:"recordedAt"`
	Seq                   uint64            `json:"-"`
	Actor                 Actor             `json:"actor"`
	InitiatedBy           *Actor            `json:"initiatedBy,omitempty"`
	ApprovedBy            *Actor            `json:"approvedBy,omitempty"`
	ExecutedAs            *Actor            `json:"executedAs,omitempty"`
	EnvironmentID         int               `json:"environmentId,omitempty"`
	StackID               int               `json:"stackId,omitempty"`
	ContainerID           string            `json:"containerId,omitempty"`
	HostID                string            `json:"hostId,omitempty"`
	TargetType            string            `json:"targetType,omitempty"`
	TargetID              string            `json:"targetId,omitempty"`
	TargetName            string            `json:"targetName,omitempty"`
	Category              string            `json:"category"`
	Action                string            `json:"action"`
	Result                string            `json:"result"`
	ReasonCode            string            `json:"reasonCode,omitempty"`
	Origin                string            `json:"origin,omitempty"`
	CorrelationID         string            `json:"correlationId,omitempty"`
	ParentEventID         string            `json:"parentEventId,omitempty"`
	RunID                 string            `json:"runId,omitempty"`
	Commit                string            `json:"commit,omitempty"`
	Revision              string            `json:"revision,omitempty"`
	StatusCode            int               `json:"statusCode,omitempty"`
	DurationMS            int64             `json:"durationMs,omitempty"`
	Changes               map[string]Change `json:"changes,omitempty"`
	Truncated             bool              `json:"truncated,omitempty"`
	Method                string            `json:"method,omitempty"`
	RateLimited           bool              `json:"rateLimited,omitempty"`
	SuppressedRateLimited uint64            `json:"suppressedRateLimited,omitempty"`
}

var categories = []string{"security", "settings", "resource", "deployment", "stack", "container", "volume", "network", "infrastructure", "credential", "audit", "read"}

func ValidCategory(c string) bool {
	for _, v := range categories {
		if c == v {
			return true
		}
	}
	return false
}

func NewID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

// One journal belongs to the server, never to an endpoint. This indirection
// also allows the background controllers to run before HTTP initialization.
var active atomic.Pointer[Store]

func Activate(s *Store) { active.Store(s) }

// Shutdown flushes and closes the active journal before the process exits.
// A journal left open is read as a crash that lost events.
func Shutdown() {
	if s := active.Load(); s != nil {
		s.Close()
	}
}
func Enabled() bool { s := active.Load(); return s != nil && s.cfg.Load().Enabled }
func EnabledFor(category string) bool {
	s := active.Load()
	return s != nil && s.cfg.Load().captures(category)
}
func Record(e Event) {
	if s := active.Load(); s != nil {
		s.Record(e)
	}
}

func (e *Event) clip(s string, n int) string {
	if len(s) > n {
		s = s[:n]
		e.Truncated = true
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
}

func (e *Event) normalizeActor(a Actor) Actor {
	switch a.Type {
	case "user", "api_token", "webhook", "gitops", "system", "unknown":
	default:
		a.Type = "unknown"
	}
	a.Name = e.clip(a.Name, 128)
	return a
}

func (e *Event) encode() []byte {
	e.RecordedAt = time.Now().Unix()
	e.SchemaVersion = 1
	if e.ID == "" {
		e.ID = NewID()
	}
	if e.Timestamp == 0 {
		e.Timestamp = e.RecordedAt
	}
	e.Actor = e.normalizeActor(e.Actor)
	for _, a := range []**Actor{&e.InitiatedBy, &e.ApprovedBy, &e.ExecutedAs} {
		if *a != nil {
			v := e.normalizeActor(**a)
			*a = &v
		}
	}
	if e.Origin != "" {
		if ip, err := netip.ParseAddr(e.Origin); err != nil {
			e.Origin = ""
		} else {
			e.Origin = ip.WithZone("").String()
		}
	}
	for _, v := range []*string{&e.ID, &e.ContainerID, &e.HostID, &e.TargetType, &e.TargetID, &e.TargetName, &e.Action, &e.Result, &e.ReasonCode, &e.CorrelationID, &e.ParentEventID, &e.RunID, &e.Commit, &e.Revision, &e.Method} {
		*v = e.clip(*v, 128)
	}
	if len(e.Changes) > 0 {
		changes := map[string]Change{}
		for key, v := range e.Changes {
			if len(changes) >= 16 || len(key) > 64 {
				e.Truncated = true
				break
			}
			k := strings.ToLower(key)
			for _, secret := range []string{"password", "secret", "token", "authorization", "cookie", "api_key", "apikey", "privatekey", "credential", "environmentvariables"} {
				if strings.Contains(k, secret) {
					v = Change{After: "changed"}
					break
				}
			}
			changes[key] = Change{e.clip(v.Before, 128), e.clip(v.After, 128)}
		}
		e.Changes = changes
	}
	data, _ := json.Marshal(e)
	if len(data) > 4096 {
		e.Changes = nil
		e.Truncated = true
		data, _ = json.Marshal(e)
	}
	if len(data) > 4096 {
		return nil
	}
	return data
}
