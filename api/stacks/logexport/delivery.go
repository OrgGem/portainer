package logexport

import (
	"bytes"
	"fmt"
	"math"
	"strings"

	portainer "github.com/portainer/portainer/api"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

const MetricsAddress = "127.0.0.1:18687"

// Limit the exported metric families and components at the source. No
// container payload, Docker labels, ACK counters or unrelated components.
const deliveryFilter = `.name == "uptime_seconds" || (starts_with(to_string(.tags.component_id) ?? "", "sink_") && includes(["component_sent_events_total", "buffer_size_events", "buffer_size_bytes", "buffer_max_size_bytes", "buffer_max_size_events", "buffer_discarded_events_total", "component_discarded_events_total", "component_errors_total", "http_client_errors_total"], .name))`

type WorkerStatus struct {
	EnvironmentID                  portainer.EndpointID
	LimitBytes, RemainingBytes     int64
	Written, Deferred              uint64
	DeleteExpired, ManageRetention bool
	Days                           map[string]int
	Retention                      map[string]RetentionReport
}

type WorkerChange struct {
	EnvironmentID portainer.EndpointID
	DestinationID string
	Days          int
	PreviewID     string
	Confirm       bool
}

type WorkerResult struct {
	PreviewID string
	Applied   bool
	Report    RetentionReport
}

type DeliveryRow struct {
	JSONFileSegmentBytes                       int64 `json:",omitempty"`
	RuleID, Source, Service, Destination, Kind string
	Observed                                   bool
	Sent, Buffered, Bytes, MaxBytes, MaxEvents uint64
	Overflow, Discarded, Errors, HTTPFailures  uint64
}

type Delivery struct {
	Destinations     map[string]string
	Worker           *WorkerStatus `json:",omitempty"`
	CheckedAt        int64
	MetricsAvailable bool
	Rows             []DeliveryRow
}

// Match the complete sink identity, including activation. Vector retains
// time series after a hot reload, even for a rule which is no longer active.
func DeliveryRows(raw []byte, cfg Config, readers map[string]int) ([]DeliveryRow, bool) {
	rows := []DeliveryRow{}
	byKey := map[string]int{}
	for _, r := range cfg.Rules {
		if readers[r.ID] < 1 || r.EnabledBy == 0 {
			continue
		}
		for _, d := range cfg.Destinations {
			if d.ID != r.Definition.DestinationID {
				continue
			}
			byKey[fmt.Sprintf("sink_%s_%d", r.ID, r.EnabledAt)] = len(rows)
			rows = append(rows, DeliveryRow{RuleID: r.ID, Source: r.SourceName, Service: r.Definition.Service, Destination: d.Name, Kind: d.Kind})
			break
		}
	}
	p := expfmt.NewTextParser(model.LegacyValidation)
	families, err := p.TextToMetricFamilies(bytes.NewReader(raw))
	if err != nil || families["vector_uptime_seconds"] == nil {
		return rows, false
	}
	for name, family := range families {
		for _, m := range family.Metric {
			key := ""
			for _, label := range m.Label {
				if label.GetName() == "component_id" {
					key = label.GetValue()
				}
			}
			i, ok := byKey[key]
			if !ok {
				continue
			}
			number := m.GetGauge().GetValue() + m.GetCounter().GetValue() + m.GetUntyped().GetValue()
			if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number >= math.Exp2(64) {
				continue
			}
			n := uint64(number)
			row := &rows[i]
			switch strings.TrimPrefix(name, "vector_") {
			case "component_sent_events_total":
				row.Sent += n
			case "buffer_size_events":
				row.Buffered += n
			case "buffer_size_bytes":
				row.Bytes += n
			case "buffer_max_size_bytes":
				row.MaxBytes += n
			case "buffer_max_size_events":
				row.MaxEvents += n
			case "buffer_discarded_events_total":
				row.Overflow += n
			case "component_discarded_events_total":
				row.Discarded += n
			case "component_errors_total":
				row.Errors += n
			case "http_client_errors_total":
				row.HTTPFailures += n
			default:
				continue
			}
			row.Observed = true
		}
	}
	return rows, true
}
