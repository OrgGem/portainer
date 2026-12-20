package logexport

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestElasticMappingValidation(t *testing.T) {
	for _, parser := range []string{"auto", "json", "postgres"} {
		require.NoError(t, Definition{Parser: parser}.ValidateElasticMapping())
	}
	for _, parser := range []string{"text", "access", "unknown"} {
		require.ErrorIs(t, Definition{Parser: parser}.ValidateElasticMapping(), ErrInvalid)
	}
	field := Field{Source: "app.user", Name: "user", Type: "string", Enabled: true}
	for _, name := range []string{"@timestamp", "_id", "_index", "_reserved", "stack_id", "environment_id", "portainer_event_id", "container_id", "container_name", "service", "stream", "secret", "client_token"} {
		f := field
		f.Name = name
		d := Definition{Parser: "json", Format: Format{Codec: "JSONL", Separator: ",", Fields: []Field{f}}}
		require.ErrorIs(t, d.ValidateElasticMapping(), ErrInvalid, name)
	}
	for _, name := range []string{"container_id", "container_name", "service", "stream"} {
		d := Definition{Parser: "text", Format: Format{Codec: "JSONL", Separator: ",", Fields: []Field{{Source: name, Name: name, Type: "string", Enabled: true}}}}
		require.NoError(t, d.ValidateElasticMapping())
		d.Format.Fields[0].Type = "integer"
		require.ErrorIs(t, d.ValidateElasticMapping(), ErrInvalid)
	}
	for _, invalid := range []Definition{
		{Parser: "auto", Format: Format{"JSONL", ",", []Field{field}}},
		{Parser: "text", Format: Format{"LOG", ",", []Field{field}}},
		{Parser: "json", Format: Format{"JSONL", ";", []Field{field}}},
		{Parser: "json", Format: Format{"JSONL", ",", []Field{field, field}}},
		{Parser: "json", Format: Format{"JSONL", ",", []Field{{Source: "message", Name: "message", Type: "string"}}}},
	} {
		require.ErrorIs(t, invalid.ValidateElasticMapping(), ErrInvalid)
	}
}

func TestElasticCollectorRejectsUnselectedReplica(t *testing.T) {
	catalog, err := ParseElasticsearch(elasticCatalog)
	require.NoError(t, err)
	target := catalog[2]
	r := testCollectorRoute()
	r.Elastic = &target
	r.Rule.Definition.ContainerIDs = []string{strings.Repeat("b", 64)}
	_, err = CollectorConfig([]CollectorRoute{r})
	require.ErrorIs(t, err, ErrInvalid)
	r.Rule.Definition.ContainerIDs = []string{r.Meta.ContainerID}
	_, err = CollectorConfig([]CollectorRoute{r})
	require.NoError(t, err)
}

func TestCollectorRejectsConflictingElasticKeys(t *testing.T) {
	catalog, err := ParseElasticsearch(elasticCatalog)
	require.NoError(t, err)
	target := catalog[2]
	target.KeyID = "cfcb2c67-73d9-44c1-a363-51e3510b04ce"
	first, second := testCollectorRoute(), testCollectorRoute()
	second.Meta.ContainerID = strings.Repeat("b", 64)
	other := target
	first.Elastic, second.Elastic = &target, &other
	graph, err := CollectorConfig([]CollectorRoute{first, second})
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(graph), target.KeyID))
	other.KeyID = "fc848eee-992e-4fb0-9a36-b25594ee9824"
	_, err = CollectorConfig([]CollectorRoute{first, second})
	require.ErrorIs(t, err, ErrInvalid)
}

func TestVectorElasticMapping(t *testing.T) {
	for _, tc := range []struct {
		parser, input, filterKey string
		fields                   []Field
		expected                 map[string]any
	}{
		{
			parser: "json", filterKey: "app.user",
			input: `{"user":"app_a","http":{"status":201},"latency":"2.25","done":true,"when":"2021-01-10T12:45:24+07:00","message":"discard-me","summary":"ok token=hidden","secret":"hidden"}`,
			fields: []Field{
				{"app.http.status", "response_code", "integer", "", true},
				{"app.latency", "elapsed", "number", "", true},
				{"app.done", "complete", "boolean", "", true},
				{"app.when", "timestamp", "timestamp", "", true},
				{"app.missing", "fallback", "integer", "5", true},
				{"app.summary", "summary", "string", "", true},
				{"app.secret", "masked", "string", "", true},
				{"message", "ignored", "string", "", false},
			},
			expected: map[string]any{"response_code": float64(201), "elapsed": 2.25, "complete": true, "timestamp": "2021-01-10T05:45:24.000Z", "fallback": float64(5), "summary": "ok token=[REDACTED]", "masked": "[REDACTED]"},
		},
		{
			parser: "text", filterKey: "app.user",
			input:    `INFO order=125 user=app_a status=200 note="hello world" private=discard-me`,
			fields:   []Field{{"app.order", "order_id", "integer", "", true}, {"app.note", "detail", "string", "", true}, {"level", "severity", "string", "", true}},
			expected: map[string]any{"order_id": float64(125), "detail": "hello world", "severity": "INFO"},
		},
		{
			parser: "access", filterKey: "app.path",
			input:    `203.0.113.5 - - [14/Dec/2026:10:21:36 +0000] "GET /app_a?id=discard-me HTTP/1.1" 201 64`,
			fields:   []Field{{"app.client_ip", "ip", "string", "", true}, {"app.status", "http_status", "integer", "", true}},
			expected: map[string]any{"ip": "203.0.113.5", "http_status": float64(201)},
		},
		{
			parser: "postgres", filterKey: "app.user", input: postgresBulkInput,
			fields:   []Field{{"app.query_string", "sql", "string", "", true}, {"app.status", "result", "string", "", true}},
			expected: map[string]any{"sql": "SELECT 1", "result": "success"},
		},
	} {
		t.Run(tc.parser, func(t *testing.T) {
			r := testCollectorRoute()
			d := &r.Rule.Definition
			d.Parser = tc.parser
			d.Filter.Conditions = []Condition{{tc.filterKey, "contains", "app_a"}}
			d.Format.Fields = tc.fields
			service := "db"
			if tc.parser == "text" {
				r.StackID = 0
				service = "standalone"
			}
			doc := vectorElasticDocument(t, r, tc.input)
			want := tc.expected
			want["environment_id"] = float64(r.EnvironmentID)
			want["stack_id"] = float64(r.StackID)
			want["container_id"] = r.Meta.ContainerID
			want["container_name"] = r.Meta.ContainerName
			want["stream"] = "stdout"
			want["service"] = service
			want["@timestamp"] = "2026-12-03T12:20:20Z"
			require.Equal(t, want, doc)
		})
	}
}
