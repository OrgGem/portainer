package logexport

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/segmentio/encoding/json"
)

const ElasticKind = "Elasticsearch"

// Operator-only HTTPS ingress. The host network authenticates the collector.
// No endpoint, credentials or arbitrary index templates come from a rule.
type ElasticTarget struct {
	EnvironmentID               portainer.EndpointID
	Name, Endpoint, IndexPrefix string
}

var elasticIndex = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func (t ElasticTarget) valid() bool {
	u, err := url.Parse(t.Endpoint)
	return err == nil && t.EnvironmentID > 0 && label.MatchString(t.Name) && elasticIndex.MatchString(t.IndexPrefix) &&
		trustedBase(t.Endpoint) && u.Scheme == "https" && !strings.EqualFold(u.Hostname(), "localhost") && !net.ParseIP(u.Hostname()).IsLoopback()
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
		if !t.valid() || targets[t.EnvironmentID].EnvironmentID != 0 {
			return nil, ErrInvalid
		}
		targets[t.EnvironmentID] = t
	}
	return targets, nil
}

func (t ElasticTarget) Fingerprint() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("elasticsearch/%d/%s/%s/%s", t.EnvironmentID, t.Name, t.Endpoint, t.IndexPrefix))))
}

// The event ID is allocated once in the transform. Retrying an overlapping
// bulk request overwrites only the corresponding document in that batch.
func (t ElasticTarget) vectorConfig() map[string]any {
	return map[string]any{
		"type": "elasticsearch", "endpoints": []string{t.Endpoint}, "api_version": "v8",
		"mode": "bulk", "bulk": map[string]string{"index": fmt.Sprintf("%s-env-%d-%%Y.%%m.%%d", t.IndexPrefix, t.EnvironmentID), "action": "index"},
		"request_retry_partial": true, "id_key": "portainer_event_id",
		"batch":       map[string]int{"max_bytes": 1 << 20, "timeout_secs": 2},
		"request":     map[string]int{"concurrency": 1, "timeout_secs": 15},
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
