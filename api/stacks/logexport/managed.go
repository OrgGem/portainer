package logexport

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/portainer/portainer/api/docker/runtimeoptions"
	"github.com/portainer/portainer/api/stacks/logsync"
	"github.com/segmentio/encoding/json"
)

const AckFile = "/var/lib/vector/portainer-ack"

// The stamp is emitted by the active topology even when applications are silent.
// It is excluded from the logical digest, which must be stable across retries.
func WithAcknowledgement(config []byte, revision uint64, operation string) ([]byte, error) {
	if revision == 0 || uuid.Validate(operation) != nil {
		return nil, ErrInvalid
	}
	var graph map[string]any
	if err := json.Unmarshal(config, &graph); err != nil {
		return nil, err
	}
	sources, ok1 := graph["sources"].(map[string]any)
	transforms, ok2 := graph["transforms"].(map[string]any)
	sinks, ok3 := graph["sinks"].(map[string]any)
	if !ok1 || !ok2 || !ok3 {
		return nil, ErrInvalid
	}
	sources["acksrc"] = map[string]any{"type": "internal_metrics", "scrape_interval_secs": 1}
	transforms["deliverymetrics"] = map[string]any{"type": "filter", "inputs": []string{"acksrc"}, "condition": deliveryFilter}
	sinks["deliveryexport"] = map[string]any{"type": "prometheus_exporter", "inputs": []string{"deliverymetrics"}, "address": MetricsAddress}
	transforms["ackfiltered"] = map[string]any{"type": "filter", "inputs": []string{"acksrc"}, "condition": `.name == "started_total" || .name == "reloaded_total"`}
	transforms["ackmetric"] = map[string]any{"type": "metric_to_log", "inputs": []string{"ackfiltered"}}
	transforms["acktag"] = map[string]any{"type": "remap", "inputs": []string{"ackmetric"}, "drop_on_error": true,
		"source": fmt.Sprintf(`. = {"message": "%d %s " + string!(.name) + " " + to_string!(.counter.value)}`, revision, operation)}
	transforms["ackonce"] = map[string]any{"type": "dedupe", "inputs": []string{"acktag"}, "fields": map[string]any{"match": []string{"message"}}}
	sinks["ackfile"] = map[string]any{"type": "file", "inputs": []string{"ackonce"}, "path": AckFile, "idle_timeout_secs": 1, "encoding": map[string]string{"codec": "text"}}
	out, err := json.Marshal(graph)
	if len(out) > 2<<20 {
		return nil, ErrLimit
	}
	return out, err
}

// Vector validate does not exercise to_regex. Feed user values only as data.
// The VRL CLI can exit zero even for a failed evaluation. Require a literal 0.
const RegexProbe = `bad = 0; for_each(array!(.patterns)) -> |i, value| { _, err = to_regex(string!(value)); if err != null { bad = i + 1 } }; bad`

func RegexInputs(rules []Rule) ([]byte, []string, error) {
	patterns := []string{}
	var locations []string
	for _, r := range rules {
		if r.Definition.Filter == nil {
			continue
		}
		for i, c := range r.Definition.Filter.Conditions {
			if c.Operator == "regex" {
				patterns = append(patterns, c.Value)
				locations = append(locations, fmt.Sprintf("rule %s, condition %d", r.ID, i+1))
			}
		}
	}
	payload, err := json.Marshal(map[string][]string{"patterns": patterns})
	return append(payload, '\n'), locations, err
}

// AckCounter ignores incomplete records and stale operations in the volume.
// On a reload, started_total from the prior process is not evidence.
func AckCounter(data []byte, revision uint64, operation string, reload bool, baseline uint64) (uint64, bool) {
	marker := fmt.Sprintf("%d %s ", revision, operation)

	var found bool
	for line := range strings.SplitAfterSeq(string(data), "\n") {
		if !strings.HasSuffix(line, "\n") || !strings.HasPrefix(line, marker) {
			continue
		}
		name, n, ok := strings.Cut(strings.TrimSuffix(line[len(marker):], "\n"), " ")
		if !ok {
			continue
		}
		value, err := strconv.ParseUint(n, 10, 64)
		if err != nil {
			continue
		}
		if !reload && name == "started_total" && value == 1 {
			return 0, true
		}
		if reload && name == "reloaded_total" && value > baseline {
			baseline, found = value, true
		}
	}
	return baseline, found
}

// ReplayCursor counts occurrences at the last Docker timestamp. Identical
// application messages are distinct events, even in the same nanosecond.
type ReplayCursor struct {
	At    int64
	Count int
}

// ExternalMount is derived from Docker inspect. Source is a volume name
// or an absolute host directory, never a path supplied in the API request.
type ExternalMount struct {
	Type     string
	Source   string
	ReadOnly bool
}

type ExternalCollector struct {
	Name          string
	ContainerName string
	ImageID       string
	Config        ExternalMount
	Data          ExternalMount
	Exports       ExternalMount
}

// CollectorRegistration extends the existing on-disk record in place.
type CollectorRegistration struct {
	External *ExternalCollector `json:",omitempty"`
	// An interrupted promotion can leave this revision on disk while a new
	// attempt is being prepared. FileSHA remains the last acknowledged file.
	ExternalStagedSHA string `json:",omitempty" swaggerignore:"true"`
	// Connection metadata is tied to this collector and its private config volume.
	ElasticConnection *ElasticTarget              `json:",omitempty"`
	ElasticVersion    int                         `json:",omitempty"`
	ElasticRetiredKey string                      `json:",omitempty"`
	DailyWorkers      map[string]logsync.Schedule `json:",omitempty"`
	Runtime           *runtimeoptions.Options     `json:",omitempty"`
	JSONFileSegments  map[string]int64            `json:",omitempty"`
	ImageChange       *ImageChange                `json:",omitempty"`
	Storage           *CollectorStorage           `json:",omitempty"`
	// Request survives retries and rollback. OperationID identifies a single
	// Vector attempt, which can change while fulfilling this request.
	Request                                               *RoutingRequest         `json:",omitempty"`
	ReplayCursors                                         map[string]ReplayCursor `json:",omitempty"`
	ReplayState                                           string                  `json:",omitempty"`
	ReplayRows                                            int                     `json:",omitempty"`
	ReplayReady                                           bool                    `json:",omitempty"`
	ReplayStarted                                         int64                   `json:",omitempty" format:"int64"`
	ReturnAt                                              int64                   `json:",omitempty" format:"int64"`
	LocalVersion                                          int                     `json:",omitempty"`
	LocalExportRoot                                       string                  `json:",omitempty"`
	Migration                                             string                  `json:",omitempty"`
	LocalLimit                                            int64                   `json:",omitempty" format:"int64"`
	CutoverAt                                             int64                   `json:",omitempty" format:"int64"`
	LastLegacyEvent                                       int64                   `json:",omitempty" format:"int64"`
	QuotaSuspended                                        bool                    `json:",omitempty"`
	DesiredDigest, AttemptStart, AttemptSHA               string
	AttemptReload                                         bool
	Baseline                                              uint64
	RetryAfter                                            int64
	Failures                                              uint8
	LastVerified                                          int64
	DesiredRevision, AppliedRevision, AttemptRevision     uint64
	OperationID, SyncState, LastError, FileSHA, StartedAt string
	ReloadCount                                           uint64
	PendingStop                                           bool
	StoppingRules                                         []string `extensions:"x-nullable"`
	ActiveRoutes                                          []string `extensions:"x-nullable"`
	PendingRoutes                                         []string `extensions:"x-nullable"`
	PendingCapacity                                       int
	HostID, ContainerID, Volume, Digest                   string
	InstalledImage                                        string
	HotReload                                             bool
	Paused                                                bool
	Applied                                               int64
	Readers                                               map[string]int `extensions:"x-nullable"`
}

// ImageChange is the maintenance journal. ContainerID in the registration
// points to the last committed collector, including after a server restart.
type ImageChange struct {
	Token, FromID, FromImage, TargetImage string
}
