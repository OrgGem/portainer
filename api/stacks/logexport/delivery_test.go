package logexport

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeliveryRowsScope(t *testing.T) {
	r := testCollectorRoute().Rule
	r.SourceName = "db"
	c := Config{Rules: []Rule{r}, Destinations: []Destination{{ID: r.Definition.DestinationID, Kind: "Host", Name: "Postgres"}}}
	metrics := []byte(`# TYPE vector_uptime_seconds gauge
vector_uptime_seconds 120
# TYPE vector_component_sent_events_total counter
vector_component_sent_events_total{component_id="sink_` + r.ID + `_1"} 23
vector_component_sent_events_total{component_id="sink_` + r.ID + `_2"} 300
vector_buffer_size_bytes{component_id="sink_` + r.ID + `_1"} 543
vector_buffer_discarded_events_total{component_id="sink_` + r.ID + `_1",intentional="true"} 14
vector_component_discarded_events_total{component_id="sink_` + r.ID + `_1"} 3
vector_component_errors_total{component_id="sink_` + r.ID + `_1",stage="send"} 2
vector_component_errors_total{component_id="sink_` + r.ID + `_1",stage="process"} 3
vector_ack_count{component_id="ackfile"} 700
`)
	readers := map[string]int{r.ID: 2}
	rows, ok := DeliveryRows(metrics, c, readers)
	require.True(t, ok)
	require.Equal(t, []DeliveryRow{{RuleID: r.ID, Source: "db", Destination: "Postgres", Kind: "Host", Observed: true, Sent: 23, Bytes: 543, Overflow: 14, Discarded: 3, Errors: 5}}, rows)
	rows, ok = DeliveryRows(metrics, c, nil)
	require.True(t, ok)
	require.Empty(t, rows)
	for _, invalid := range []string{"", "incomplete{", "vector_component_sent_events_total 10\n"} {
		rows, ok = DeliveryRows([]byte(invalid), c, readers)
		require.False(t, ok)
		require.False(t, rows[0].Observed)
	}
	c.Rules[0].EnabledAt += 2
	rows, ok = DeliveryRows(metrics, c, readers)
	require.True(t, ok)
	require.False(t, rows[0].Observed)
}
