package logexport

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/segmentio/encoding/json"
)

// Only the operator can provision endpoints and tenant credentials. Never
// serialize this struct into a client response or the log mapping database.
type LokiTarget struct {
	EnvironmentID                           portainer.EndpointID
	Name, Endpoint, Tenant, TokenFile       string
	GrafanaURL, DatasourceUID, DashboardUID string
}

var bearerValue = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)
var uidPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,40}$`)
var simplePath = regexp.MustCompile(`^(/[a-zA-Z0-9_-]+)*$`)
var correlationID = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,128}$`)
var revision = regexp.MustCompile(`^[a-f0-9]{40}([a-f0-9]{24})?$`)

func trustedBase(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || !simplePath.MatchString(u.Path) || strings.ContainsAny(raw, "$#{}%\\") {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost")
}

func ParseLoki(raw string) (map[portainer.EndpointID]LokiTarget, error) {
	if raw == "" {
		return nil, nil
	}
	var list []LokiTarget
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if len(raw) > 65536 || d.Decode(&list) != nil || !errors.Is(d.Decode(new(any)), io.EOF) || len(list) > 128 {
		return nil, ErrInvalid
	}
	targets := make(map[portainer.EndpointID]LokiTarget)
	tenants := map[string]bool{}
	sources := map[string]bool{}
	for _, t := range list {
		key := strings.ToLower(t.Endpoint) + "/" + t.Tenant
		source := strings.ToLower(t.GrafanaURL) + "/" + t.DatasourceUID
		if t.EnvironmentID < 1 || targets[t.EnvironmentID].EnvironmentID != 0 || tenants[key] || sources[source] || !label.MatchString(t.Name) || !trustedBase(t.Endpoint) || !uidPattern.MatchString(t.Tenant) || !trustedBase(t.GrafanaURL) || !uidPattern.MatchString(t.DatasourceUID) || !uidPattern.MatchString(t.DashboardUID) {
			return nil, ErrInvalid
		}
		if t.TokenFile != "" && (!filepath.IsAbs(t.TokenFile) || filepath.Clean(t.TokenFile) != t.TokenFile) {
			return nil, ErrInvalid
		}
		tenants[key] = true
		sources[source] = true
		targets[t.EnvironmentID] = t
	}
	return targets, nil
}

func (t LokiTarget) Fingerprint() string {
	if t.EnvironmentID <= 0 {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s/%s/%s/%s", t.EnvironmentID, t.Name, t.Endpoint, t.Tenant, t.TokenFile))))
}

func (t LokiTarget) Dashboard(stack portainer.StackID, service, container string, started, finished int64) string {
	if t.EnvironmentID < 1 || !trustedBase(t.GrafanaURL) || !uidPattern.MatchString(t.DashboardUID) || !uidPattern.MatchString(t.DatasourceUID) {
		return ""
	}
	params := url.Values{"var-environment": {strconv.Itoa(int(t.EnvironmentID))}, "var-datasource": {t.DatasourceUID}, "var-stack": {strconv.Itoa(int(stack))}, "from": {"now-1h"}, "to": {"now"}}
	if serviceName.MatchString(service) {
		params.Set("var-service", service)
	}
	if containerDirectory.MatchString("container-" + container) {
		params.Set("var-container", container)
	}
	if started > 0 {
		params.Set("from", strconv.FormatInt((started-300)*1000, 10))
		params.Set("to", strconv.FormatInt((max(finished, started)+900)*1000, 10))
	}
	return t.GrafanaURL + "/d/" + t.DashboardUID + "/portainer-logs?" + params.Encode()
}

// MaxElasticContainers is bounded by the collector's total replica route budget.
const MaxElasticContainers = 32

// IncludesContainer compares full Docker IDs. A selected replica never
// follows a replacement container with the same name or Compose labels.
func (d Definition) IncludesContainer(id string) bool {
	return len(d.ContainerIDs) == 0 || slices.Contains(d.ContainerIDs, id)
}

func (d Definition) restrictedSearch() bool {
	return d.Filter != nil || len(d.ContainerIDs) > 0 || len(d.Format.Fields) > 0
}

// Only Elasticsearch accepts a custom document shape or pinned stack replicas.
// Other routing and storage properties are always derived by the server.
func searchDefinition(change Change, kind string) (Definition, error) {
	svc := change.Definition.Service
	parser := change.Definition.Parser
	if parser == "" {
		parser = "auto"
	}
	definition := Definition{Service: svc, Stream: "both", Parser: parser, Filter: change.Definition.Filter, TemplateID: strings.ToLower(kind), Format: Format{Codec: "JSONL"}}
	if kind == ElasticKind {
		input := change.Definition
		input.Parser = parser
		if err := input.ValidateElasticMapping(); err != nil {
			return Definition{}, err
		}
		if len(input.Format.Fields) > 0 {
			definition.Format = input.Format
		}
		if len(input.ContainerIDs) > 0 {
			if !strings.HasPrefix(change.SourceID, "stack/") || len(input.ContainerIDs) > MaxElasticContainers {
				return Definition{}, fmt.Errorf("%w: select up to %d containers in this stack", ErrInvalid, MaxElasticContainers)
			}
			ids := slices.Clone(input.ContainerIDs)
			slices.Sort(ids)
			for i, id := range ids {
				if !containerDirectory.MatchString("container-"+id) || i > 0 && id == ids[i-1] {
					return Definition{}, fmt.Errorf("%w: select distinct Docker container IDs", ErrInvalid)
				}
			}
			definition.ContainerIDs = ids
		}
	} else if !slices.Contains([]string{"auto", "json", "postgres"}, parser) || len(change.Definition.ContainerIDs) > 0 {
		return Definition{}, ErrInvalid
	}
	if err := definition.ValidateFilter(); err != nil {
		return Definition{}, err
	}
	return definition, nil
}

func (c *Config) startSearch(change Change, name string, services []string, global bool) error {
	kind := change.Kind
	if kind == "" {
		kind = "Loki"
	}
	if kind != "Loki" && kind != ElasticKind {
		return ErrInvalid
	}
	sameKind := func(r Rule) bool { return c.SearchRule(r) && c.ElasticRule(r) == (kind == ElasticKind) }
	definition, err := searchDefinition(change, kind)
	if err != nil {
		return err
	}
	svc := definition.Service
	// A wider fallback must never silently resume unfiltered delivery when
	// a service-specific filter, field projection or replica selection stops.
	for _, r := range c.Rules {
		if r.EnabledBy != 0 && r.SourceID == change.SourceID && sameKind(r) &&
			(svc == "" || r.Definition.Service == "") && (r.Definition.restrictedSearch() || definition.restrictedSearch()) {
			return fmt.Errorf("%w: stop overlapping stack or service %s exports first", ErrInvalid, kind)
		}
	}
	if !global || change.Actor <= 0 || change.SourceID == "" || change.Binding == "" || change.ApprovedBinding != change.Binding || !label.MatchString(change.Name) || svc != "" && !slices.Contains(services, svc) {
		return ErrInvalid
	}
	var dest string
	for _, d := range c.Destinations {
		if d.Kind == kind && c.SearchBindings[d.ID] == change.Binding {
			dest = d.ID
			break
		}
	}
	if dest == "" {
		if len(c.Destinations) >= 64 {
			return ErrLimit
		}
		if c.SearchBindings == nil {
			c.SearchBindings = make(map[string]string)
		}
		dest = uuid.NewString()
		c.Destinations = append(c.Destinations, Destination{dest, change.Name, kind})
		c.SearchBindings[dest] = change.Binding
	}
	definition.DestinationID = dest
	reuseIdx := -1
	for i, r := range c.Rules {
		if r.SourceID == change.SourceID && r.Definition.Service == svc && sameKind(r) {
			if r.EnabledBy != 0 {
				return ErrInvalid
			}
			if r.Definition.DestinationID == dest && reuseIdx < 0 {
				reuseIdx = i
			}
		}
	}
	if reuseIdx >= 0 {
		r := c.Rules[reuseIdx]
		if !reflect.DeepEqual(r.Definition, definition) {
			if r.Definition.restrictedSearch() && change.Definition.Parser == "" {
				return fmt.Errorf("%w: explicitly choose a search input to change an existing restriction", ErrInvalid)
			}
			c.Rules[reuseIdx].Version++
			c.Rules[reuseIdx].Definition = definition
		}
		c.Rules[reuseIdx].EnabledBy = change.Actor
		c.Rules[reuseIdx].EnabledAt = time.Now().UnixNano()
		return nil
	}
	if len(c.Rules) >= 512 {
		return ErrLimit
	}
	c.Rules = append(c.Rules, Rule{ID: uuid.NewString(), SourceID: change.SourceID, SourceName: name, Version: 1, EnabledBy: change.Actor, EnabledAt: time.Now().UnixNano(), Definition: definition})
	return nil
}
func (c Config) SearchRule(r Rule) bool { return c.SearchBindings[r.Definition.DestinationID] != "" }

func (t LokiTarget) vectorConfig() map[string]any {
	return map[string]any{
		"type": "loki", "endpoint": t.Endpoint, "tenant_id": t.Tenant, "inputs": []string{"portainer"},
		"labels":   map[string]string{"environment": strconv.Itoa(int(t.EnvironmentID)), "stack": "{{ stack_id }}", "service": "{{ service }}", "stream": "{{ stream }}"},
		"encoding": map[string]string{"codec": "text"}, "remove_label_fields": true,
		"batch":       map[string]any{"timeout_secs": 1, "max_bytes": 1 << 20},
		"buffer":      map[string]any{"type": "memory", "max_events": ArchiveQueueEvents, "when_full": "block"},
		"request":     map[string]any{"concurrency": 1, "timeout_secs": 10},
		"healthcheck": map[string]any{"enabled": false},
	}
}

func (t LokiTarget) Start(ctx context.Context, binary string) (*Archive, error) {
	sink := t.vectorConfig()
	env := []string{"VECTOR_LOG=error"}
	if t.TokenFile != "" {
		st, err := os.Lstat(t.TokenFile)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 8192 {
			return nil, ErrStorage
		}
		b, err := os.ReadFile(t.TokenFile)
		token := strings.TrimSpace(string(b))
		if err != nil || !bearerValue.MatchString(token) {
			return nil, ErrStorage
		}
		sink["auth"] = map[string]string{"strategy": "bearer", "token": "${PORTAINER_LOKI_TOKEN}"}
		// Vector 0.63 defaults to literal strings. This process receives only
		// the generated config, a private HOME and a single validated bearer.
		env = append(env, "VECTOR_DANGEROUSLY_ALLOW_ENV_VAR_INTERPOLATION=true", "PORTAINER_LOKI_TOKEN="+token)
	}
	return startArchive(ctx, binary, sink, env)
}

func (a *Archive) Search(e Event, env portainer.EndpointID, stack portainer.StackID) error {
	return a.SearchWithFilter(context.Background(), e, env, stack, Definition{Parser: "auto"}, nil)
}

func (a *Archive) SearchWithFilter(ctx context.Context, e Event, env portainer.EndpointID, stack portainer.StackID, d Definition, engine *FilterEngine) error {
	app, err := d.filteredInput(e, engine)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Only allowlisted fields leave the server. Application JSON can never
	// replace a Docker identity, timestamp, stream or Git revision.
	svc := e.Service
	if svc == "" {
		svc = "standalone"
	}
	record := map[string]any{
		"schema": 1, "timestamp": e.Time.UTC().Format(time.RFC3339Nano), "environment_id": env, "environment_name": e.Environment,
		"stack_id": stack, "stack_name": e.Stack, "service": svc, "stream": e.Stream, "container_id": e.ContainerID, "container_name": e.ContainerName,
	}
	if revision.MatchString(e.Commit) {
		record["deployment_commit"] = e.Commit
	}
	msg := e.Message
	if d.Parser == "postgres" {
		for _, key := range []string{"datetime", "event_action", "query_string", "status", "user", "application_name", "dbname"} {
			record[key] = scalar(app[key], "string")
		}
		msg, _ = app["query_string"].(string)
		record["level"] = "info"
		if app["status"] == "error" {
			record["level"] = "error"
		}
	} else if app != nil || json.Unmarshal([]byte(msg), &app) == nil && app != nil {
		msg, _ = app["message"].(string)
		if msg == "" {
			msg, _ = app["msg"].(string)
		}
		for _, key := range []string{"request_id", "trace_id"} {
			if v, ok := app[key].(string); ok && correlationID.MatchString(v) {
				record[key] = v
			}
		}
		if v, ok := app["level"].(string); ok {
			level := strings.ToLower(v)
			if slices.Contains([]string{"trace", "debug", "info", "warn", "warning", "error", "fatal", "panic"}, level) {
				record["level"] = level
			}
		}
	}
	record["message"] = assignment.ReplaceAllString(msg, "$1=[REDACTED]")
	body, err := json.Marshal(record)
	if err != nil || len(body) > 240<<10 {
		return ErrLimit
	}
	return a.send(map[string]string{"message": string(body), "timestamp": e.Time.UTC().Format(time.RFC3339Nano), "stack_id": strconv.Itoa(int(stack)), "service": svc, "stream": e.Stream})
}
