package logexport

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/segmentio/encoding/json"
)

const ElasticKind = "Elasticsearch"

// ElasticTarget is provisioned by a server operator or a global administrator.
// KeyID references a file on the collector. Credentials never enter rules,
// the Portainer database, or the generated Vector configuration.
type ElasticTarget struct {
	EnvironmentID               portainer.EndpointID
	Name, Endpoint, IndexPrefix string
	KeyID                       string `json:",omitempty"`
}

var elasticIndex = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func isAmbiguousNumericHost(host string) bool {
	if host == "" {
		return false
	}
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		if _, err := strconv.ParseUint(part, 0, 32); err != nil {
			return false
		}
	}
	return true
}

func (t ElasticTarget) Valid() bool {
	u, err := url.Parse(t.Endpoint)
	if err != nil || len(t.Endpoint) > 2048 || strings.HasSuffix(u.Host, ":") || t.KeyID != "" && !destinationID.MatchString(t.KeyID) {
		return false
	}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return false
		}
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
			return false
		}
	} else if isAmbiguousNumericHost(host) {
		return false
	}
	return t.EnvironmentID > 0 && label.MatchString(t.Name) && elasticIndex.MatchString(t.IndexPrefix) &&
		trustedBase(t.Endpoint) && u.Scheme == "https"
}

func ParseElasticsearch(raw string) (map[portainer.EndpointID]ElasticTarget, error) {
	if raw == "" {
		return nil, nil
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	var list []ElasticTarget
	if len(raw) > 65536 || d.Decode(&list) != nil || !errors.Is(d.Decode(new(any)), io.EOF) || len(list) > 128 || list == nil {
		return nil, ErrInvalid
	}
	targets := make(map[portainer.EndpointID]ElasticTarget)
	for _, t := range list {
		if t.KeyID != "" || !t.Valid() || targets[t.EnvironmentID].EnvironmentID != 0 {
			return nil, ErrInvalid
		}
		targets[t.EnvironmentID] = t
	}
	return targets, nil
}

func (t ElasticTarget) Fingerprint() string {
	identity := fmt.Sprintf("elasticsearch/%d/%s/%s/%s", t.EnvironmentID, t.Name, t.Endpoint, t.IndexPrefix)
	if t.KeyID != "" {
		// The secret file changes on rotation. Keep stopped mappings reusable
		// for the same destination and authentication mode.
		identity += "/api-key"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}

// The event ID is allocated once in the transform. Retrying an overlapping
// bulk request overwrites only the corresponding document in that batch.
func (t ElasticTarget) vectorConfig() map[string]any {
	request := map[string]any{"concurrency": 1, "timeout_secs": 15}
	if t.KeyID != "" {
		request["headers"] = map[string]string{"Authorization": "ApiKey SECRET[elastic.key]"}
	}
	return map[string]any{
		"type": "elasticsearch", "endpoints": []string{t.Endpoint}, "api_version": "v8",
		"mode": "bulk", "bulk": map[string]string{"index": fmt.Sprintf("%s-env-%d-%%Y.%%m.%%d", t.IndexPrefix, t.EnvironmentID), "action": "index"},
		"request_retry_partial": true, "id_key": "portainer_event_id",
		"batch":       map[string]int{"max_bytes": 1 << 20, "timeout_secs": 2},
		"request":     request,
		"buffer":      map[string]any{"type": "memory", "max_events": ArchiveQueueEvents, "when_full": "block"},
		"healthcheck": map[string]bool{"enabled": false},
	}
}

func (c Config) ElasticRule(r Rule) bool {
	for _, d := range c.Destinations {
		if d.ID == r.Definition.DestinationID {
			return d.Kind == ElasticKind
		}
	}
	return false
}

// VectorSecrets uses Vector's file backend. The collector mounts /config read-only.
func (t ElasticTarget) VectorSecrets() map[string]any {
	return map[string]any{"elastic": map[string]string{"type": "file", "path": "/config/elastic-" + t.KeyID + ".json"}}
}

// CheckConfig runs with vector validate. It exercises the same TLS settings,
// key and network as the actual sink without reading or writing any events.
func (t ElasticTarget) CheckConfig() ([]byte, error) {
	if !t.Valid() {
		return nil, ErrInvalid
	}
	sink := t.vectorConfig()
	sink["inputs"] = []string{"input"}
	sink["healthcheck"] = map[string]bool{"enabled": true}
	graph := map[string]any{
		"data_dir": "/var/lib/vector",
		"sources":  map[string]any{"input": map[string]string{"type": "stdin"}},
		"sinks":    map[string]any{"check": sink},
	}
	if t.KeyID != "" {
		graph["secret"] = t.VectorSecrets()
	}
	return json.Marshal(graph)
}

// A server-provisioned destination is authoritative. Editing settings in the
// UI cannot substitute an endpoint or a credential for a provisioned target.
func (reg CollectorRegistration) ElasticsearchTarget(id portainer.EndpointID, catalog map[portainer.EndpointID]ElasticTarget) (ElasticTarget, bool) {
	if t, ok := catalog[id]; ok {
		return t, true
	}
	t := reg.ElasticConnection
	if reg.ContainerID == "" || t == nil || t.EnvironmentID != id || !t.Valid() {
		return ElasticTarget{}, false
	}
	return *t, true
}
