// Package logexport stores draft routing and schema definitions. It never
// contains destination credentials, collected logs or example events.
package logexport

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
)

const Bucket = portainer.LogExportBucket

var ErrConflict = errors.New("configuration changed, reload and retry")
var ErrInvalid = errors.New("invalid log export settings")

type Field struct {
	Source, Name, Type, Default string
	Enabled                     bool
}
type Format struct {
	Codec, Separator string
	Fields           []Field `extensions:"x-nullable"`
}
type Template struct {
	ID, Name, SourceID string
	Format             Format
}
type Destination struct {
	ID, Name, Kind string
}
type Definition struct {
	ContainerIDs                                             []string `json:",omitempty"`
	Filter                                                   *Filter  `json:",omitempty"`
	Service, DestinationID, Path, Stream, Parser, TemplateID string
	Format                                                   Format
}
type Rule struct {
	EnabledBy                portainer.UserID
	EnabledAt                int64
	ID, SourceID, SourceName string
	Version                  int
	Definition               Definition
	Previous                 *Definition `extensions:"x-nullable"`
}
type Config struct {
	SearchBindings map[string]string          `json:",omitempty"`
	S3Bindings     map[string]string          `json:",omitempty"`
	Retention      map[string]RetentionPolicy `json:",omitempty"`
	Version        int
	Destinations   []Destination
	Templates      []Template
	Rules          []Rule
}
type Change struct {
	Binding                          string
	ApprovedBinding                  string           `json:"-"`
	Actor                            portainer.UserID `json:"-"`
	Version                          int
	Action, ID, Name, Kind, SourceID string
	Definition                       Definition
}

var (
	segment    = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$`)
	identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	label      = regexp.MustCompile(`^[\p{L}0-9][\p{L}0-9 _.-]{0,47}$`)
	numeric    = regexp.MustCompile(`^-?(0|[1-9]\d*)(\.\d+)?([eE][+-]?\d+)?$`)
)

func validKey(k string) bool {
	return identifier.MatchString(k) && !slices.Contains([]string{"constructor", "prototype", "__proto__"}, k)
}

func validSource(s string) bool {
	if slices.Contains([]string{"timestamp", "environment", "stack", "service", "container_name", "container_id", "stream", "message", "level", "git_commit"}, s) {
		return true
	}
	keys := strings.Split(s, ".")
	if len(keys) < 2 || len(keys) > 6 || keys[0] != "app" {
		return false
	}
	for _, k := range keys[1:] {
		if !validKey(k) {
			return false
		}
	}
	return true
}

func validDefault(f Field) bool {
	if len(f.Default) > 256 {
		return false
	}
	switch f.Type {
	case "string":
		return true
	case "integer", "number":
		if f.Default == "" {
			return true
		}
		n, err := strconv.ParseFloat(f.Default, 64)
		return err == nil && numeric.MatchString(f.Default) && (f.Type != "integer" || math.Abs(n) <= 9007199254740991 && math.Trunc(n) == n)
	case "boolean":
		return f.Default == "" || f.Default == "true" || f.Default == "false"
	case "timestamp":
		_, err := time.Parse(time.RFC3339Nano, f.Default)
		return f.Default == "" || err == nil
	}
	return false
}

func (f Format) Validate() error {
	if !slices.Contains([]string{"CSV", "TSV", "JSONL", "LOG"}, f.Codec) || !slices.Contains([]string{",", ";", "|"}, f.Separator) || len(f.Fields) > 64 {
		return ErrInvalid
	}
	seen := map[string]bool{}
	for _, v := range f.Fields {
		if !validSource(v.Source) || !validKey(v.Name) || !validDefault(v) {
			return fmt.Errorf("%w: check field names, sources and defaults", ErrInvalid)
		}
		if v.Enabled {
			if f.Codec == "LOG" && (v.Type != "string" || len(seen) > 0) {
				return fmt.Errorf("%w: raw text requires one string field", ErrInvalid)
			}
			if seen[v.Name] {
				return fmt.Errorf("%w: duplicate output name", ErrInvalid)
			}
			seen[v.Name] = true
		}
	}
	if len(seen) == 0 {
		return fmt.Errorf("%w: enable at least one field", ErrInvalid)
	}
	return nil
}

func (c *Config) apply(change Change, name string, services []string, global bool) error {
	if c.Version != change.Version {
		return ErrConflict
	}
	src := change.SourceID
	d := change.Definition
	if len(d.ContainerIDs) > 0 && (change.Action != "start-search" || change.Kind != ElasticKind) {
		return fmt.Errorf("%w: only Elasticsearch can select individual stack containers", ErrInvalid)
	}
	switch change.Action {
	case "start-search":
		if err := c.startSearch(change, name, services, global); err != nil {
			return err
		}
	case "destination":
		if !global || !label.MatchString(change.Name) || !slices.Contains([]string{"Host", "S3"}, change.Kind) || len(c.Destinations) >= 64 || slices.ContainsFunc(c.Destinations, func(t Destination) bool { return strings.EqualFold(t.Name, change.Name) }) {
			return ErrInvalid
		}
		c.Destinations = append(c.Destinations, Destination{uuid.NewString(), change.Name, change.Kind})
	case "bind-s3":
		if !global || change.ApprovedBinding == "" || change.ApprovedBinding != change.Binding ||
			!slices.ContainsFunc(c.Destinations, func(d Destination) bool { return d.Kind == "S3" && d.ID == change.ID }) ||
			slices.ContainsFunc(c.Rules, func(r Rule) bool { return r.Definition.DestinationID == change.ID && r.EnabledBy != 0 }) {
			return ErrInvalid
		}
		if c.S3Bindings == nil {
			c.S3Bindings = make(map[string]string)
		}
		c.S3Bindings[change.ID] = change.ApprovedBinding
	case "template":
		if src == "" || !label.MatchString(change.Name) || len(c.Templates) >= 256 || slices.ContainsFunc(c.Templates, func(t Template) bool { return t.SourceID == src && strings.EqualFold(t.Name, change.Name) }) {
			return ErrInvalid
		}
		if err := d.ValidateFilter(); err != nil {
			return err
		}
		if err := d.Format.Validate(); err != nil {
			return err
		}
		c.Templates = append(c.Templates, Template{uuid.NewString(), change.Name, src, d.Format})
	case "start", "stop":
		if !global || change.Actor == 0 {
			return ErrInvalid
		}
		i := slices.IndexFunc(c.Rules, func(r Rule) bool { return r.ID == change.ID && r.SourceID == src })
		if i < 0 {
			return ErrInvalid
		}
		rule := &c.Rules[i]
		if change.Action == "start" {
			if rule.EnabledBy != 0 || (!c.HostRule(*rule) && !c.ArchiveRule(*rule)) {
				return ErrInvalid
			}
			rule.EnabledBy = change.Actor
			rule.EnabledAt = time.Now().UnixNano()
		} else {
			rule.EnabledBy = 0
			rule.EnabledAt = 0
		}
	case "save", "delete":
		i := slices.IndexFunc(c.Rules, func(r Rule) bool { return r.SourceID == src && r.ID == change.ID })
		if src == "" || change.ID != "" && i < 0 {
			return ErrInvalid
		}
		if i >= 0 && c.Rules[i].EnabledBy != 0 {
			return fmt.Errorf("%w: stop continuous export before editing", ErrInvalid)
		}
		if change.Action == "delete" {
			if i < 0 {
				return ErrInvalid
			}
			c.Rules = slices.Delete(c.Rules, i, i+1)
			break
		}
		if i >= 0 && c.SearchRule(c.Rules[i]) || c.SearchBindings[d.DestinationID] != "" {
			return ErrInvalid
		}
		if d.Service != "" && !slices.Contains(services, d.Service) || !slices.Contains([]string{"both", "stdout", "stderr"}, d.Stream) || !slices.Contains([]string{"text", "json", "postgres", "access"}, d.Parser) || len(d.Path) > 256 {
			return ErrInvalid
		}
		for p := range strings.SplitSeq(d.Path, "/") {
			if !segment.MatchString(p) {
				return fmt.Errorf("%w: use a relative path", ErrInvalid)
			}
		}
		if !slices.ContainsFunc(c.Destinations, func(t Destination) bool { return t.ID == d.DestinationID }) {
			return ErrInvalid
		}
		if !slices.Contains([]string{"application", "http", "compact", "deployment", "tabular", "postgres", "access", "haproxy", "container-archive", "raw-text"}, d.TemplateID) && !slices.ContainsFunc(c.Templates, func(t Template) bool { return t.SourceID == src && t.ID == d.TemplateID }) {
			return ErrInvalid
		}
		if err := d.ValidateFilter(); err != nil {
			return err
		}
		if err := d.Format.Validate(); err != nil {
			return err
		}
		for _, r := range c.Rules {
			if r.SourceID == src && r.ID != change.ID && r.Definition.DestinationID == d.DestinationID && r.Definition.Service == d.Service {
				return fmt.Errorf("%w: a rule already exists for this source and destination", ErrInvalid)
			}
		}
		if i < 0 {
			if len(c.Rules) >= 512 {
				return ErrInvalid
			}
			c.Rules = append(c.Rules, Rule{ID: uuid.NewString(), SourceID: src, SourceName: name, Version: 1, Definition: d})
		} else {
			old := c.Rules[i].Definition
			c.Rules[i].Previous = &old
			c.Rules[i].Definition = d
			c.Rules[i].Version++
		}
	default:
		return ErrInvalid
	}
	c.Version++
	return nil
}

func read(tx portainer.Transaction, key []byte) (Config, error) {
	var c Config
	err := tx.GetObject(Bucket, key, &c)
	if err != nil && !dataservices.IsErrObjectNotFound(err) {
		return Config{}, err
	}
	if c.Rules == nil {
		c.Rules = []Rule{}
	}
	if c.Templates == nil {
		c.Templates = []Template{}
	}
	if c.Destinations == nil {
		c.Destinations = []Destination{}
	}
	return c, nil
}

func HasCollector(db dataservices.DataStore, id portainer.EndpointID) (registered bool, err error) {
	err = db.ViewTx(func(tx dataservices.DataStoreTx) error {
		var e error
		registered, e = tx.Endpoint().HasLogCollector(id)
		return e
	})
	return
}

func Read(db dataservices.DataStore, id portainer.EndpointID) (c Config, err error) {
	err = db.Connection().ViewTx(func(tx portainer.Transaction) error {
		var e error
		c, e = read(tx, []byte(fmt.Sprint(id)))
		return e
	})
	return
}

// ChangeResult is returned to the caller only. The stored configuration
// retains its original shape and never contains a stale operation receipt.
type ChangeResult struct {
	Config
	Operation *RoutingRequest `json:",omitempty"`
}

type RoutingRequest struct {
	ID       string
	Revision uint64
}

func Update(db dataservices.DataStore, id portainer.EndpointID, change Change, name string, services []string, global bool) (Config, error) {
	result, err := UpdateWithReceipt(db, id, change, name, services, global)
	return result.Config, err
}

func UpdateWithReceipt(db dataservices.DataStore, id portainer.EndpointID, change Change, name string, services []string, global bool) (ChangeResult, error) {
	var request *RoutingRequest
	key := []byte(fmt.Sprint(id))
	var c Config
	err := db.Connection().UpdateTx(func(tx portainer.Transaction) error {
		var err error
		c, err = read(tx, key)
		if err != nil {
			return err
		}
		if err = c.apply(change, name, services, global); err != nil {
			return err
		}
		// Commit the routing intent and rule atomically. A disconnected
		// caller must never leave the old digest eligible for a fast path.
		if change.Action == "start" || change.Action == "stop" || change.Action == "start-search" || change.Action == "save" || change.Action == "delete" {
			var reg CollectorRegistration
			k := portainer.LogCollectorKey(id)
			if err := tx.GetObject(Bucket, k, &reg); err == nil {
				if reg.PendingStop && change.Action != "stop" {
					return ErrConflict
				}
				if change.Action == "save" || change.Action == "delete" {
					return tx.UpdateObject(Bucket, key, &c)
				}
				if reg.Paused && change.Action != "stop" {
					return ErrConflict
				}
				reg.DesiredRevision++
				request = &RoutingRequest{ID: uuid.NewString(), Revision: reg.DesiredRevision}
				reg.Request = request
				reg.SyncState = "Pending"
				if change.Action == "stop" {
					reg.PendingStop = true
					if !slices.Contains(reg.StoppingRules, change.ID) {
						reg.StoppingRules = append(reg.StoppingRules, change.ID)
					}
				}
				if err := tx.UpdateObject(Bucket, k, &reg); err != nil {
					return err
				}
			} else if !dataservices.IsErrObjectNotFound(err) {
				return err
			}
		}
		return tx.UpdateObject(Bucket, key, &c)
	})
	if err != nil {
		return ChangeResult{}, err
	}
	return ChangeResult{Config: c, Operation: request}, nil
}

func (c Config) HostRule(rule Rule) bool {
	return slices.ContainsFunc(c.Destinations, func(d Destination) bool { return d.Kind == "Host" && d.ID == rule.Definition.DestinationID })
}

// PreviewActivation applies the same guards as Update to an isolated DB snapshot.
// No Docker operation runs in the transaction that persists a rule change.
func PreviewActivation(db dataservices.DataStore, id portainer.EndpointID, change Change, name string, services []string) (Config, error) {
	c, err := Read(db, id)
	if err != nil {
		return Config{}, err
	}
	if change.Action != "start" && change.Action != "start-search" {
		return Config{}, ErrInvalid
	}
	err = c.apply(change, name, services, true)
	return c, err
}
