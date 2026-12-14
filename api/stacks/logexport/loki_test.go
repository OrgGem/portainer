package logexport

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

const sampleLoki = `[{"EnvironmentID":1,"Name":"Review Loki","Endpoint":"http://127.0.0.1:3100","Tenant":"portainer-review","GrafanaURL":"http://127.0.0.1:3300","DatasourceUID":"pt-loki","DashboardUID":"portainer-logs"}]`

func TestLokiScopeAndDashboard(t *testing.T) {
	ts, err := ParseLoki(sampleLoki)
	require.NoError(t, err)
	target := ts[1]
	for _, u := range []string{"http://external.invalid", "https://a:b@host", "https://host?token=secret", "https://host/#settings", "https://host/../abc"} {
		_, err = ParseLoki(strings.Replace(sampleLoki, target.Endpoint, u, 1))
		require.ErrorIs(t, err, ErrInvalid)
	}
	_, err = ParseLoki(strings.TrimSuffix(sampleLoki, "]") + "," + strings.TrimPrefix(strings.Replace(sampleLoki, "ID\":1", "ID\":2", 1), "["))
	require.ErrorIs(t, err, ErrInvalid)
	link := target.Dashboard(7, "api", strings.Repeat("a", 64), 1000, 1010)
	u, err := url.Parse(link)
	require.NoError(t, err)
	require.Equal(t, "/d/portainer-logs/portainer-logs", u.Path)
	require.Equal(t, "700000", u.Query().Get("from"))
	require.Equal(t, "1910000", u.Query().Get("to"))
	require.Equal(t, "7", u.Query().Get("var-stack"))
	require.Equal(t, "api", u.Query().Get("var-service"))
	require.NotContains(t, link, target.Tenant)
	c := Config{}
	change := Change{Action: "start-search", Actor: 1, SourceID: "stack/7/10", Name: "Review Loki", Binding: target.Fingerprint(), Definition: Definition{Service: "api"}}
	require.ErrorIs(t, c.apply(change, "shop", []string{"api"}, true), ErrInvalid)
	change.ApprovedBinding = change.Binding
	require.ErrorIs(t, c.apply(change, "shop", []string{"api"}, false), ErrInvalid)
	require.NoError(t, c.apply(change, "shop", []string{"api"}, true))
	require.True(t, c.SearchRule(c.Rules[0]))
	require.False(t, c.ArchiveRule(c.Rules[0]))
	require.Empty(t, c.Rules[0].Definition.Path)
	require.NoError(t, c.apply(Change{Action: "stop", Actor: 1, ID: c.Rules[0].ID, SourceID: change.SourceID, Version: 1}, "", nil, true))
	require.ErrorIs(t, c.apply(Change{Action: "start", Actor: 1, ID: c.Rules[0].ID, SourceID: change.SourceID, Version: 2}, "", nil, true), ErrInvalid)
}

func TestSearchSchema(t *testing.T) {
	var buf bytes.Buffer
	a := Archive{input: &captureBuffer{&buf}, done: make(chan struct{})}
	e := Event{Message: `{"level":"ERROR","message":"payment token=abc","environment_id":99,"container_id":"imposter","request_id":"rf-3","unknown":"ignored"}`, Service: "worker", ContainerID: "real", Stream: "stdout"}
	require.NoError(t, a.Search(e, 1, 4))
	var line map[string]string
	require.NoError(t, json.Unmarshal(buf.Bytes(), &line))
	require.Equal(t, "4", line["stack_id"])
	require.JSONEq(t, `{"timestamp":"0001-01-01T00:00:00Z","environment_id":1,"stack_id":4,"schema":1,"container_name":"","container_id":"real","environment_name":"","stack_name":"","service":"worker","stream":"stdout","level":"error","request_id":"rf-3","message":"payment token=[REDACTED]"}`, line["message"])
}

type captureBuffer struct{ *bytes.Buffer }

func (*captureBuffer) Close() error { return nil }

func TestReviewLoki(t *testing.T) {
	if os.Getenv("TEST_LOKI_REVIEW") != "1" {
		t.Skip("requires local compose.review.yaml")
	}
	targets, err := ParseLoki(sampleLoki)
	require.NoError(t, err)
	target := targets[1]
	a, err := target.Start(t.Context(), os.Getenv("TEST_VECTOR_BINARY"))
	require.NoError(t, err)
	defer a.Close(false)
	unique := time.Now().Format("150405.000000")
	timestamp := time.Now().UTC().Add(-3 * time.Second)
	require.NoError(t, a.Search(Event{Time: timestamp, Message: `{"message":"sample-` + unique + `","level":"INFO"}`, ContainerID: strings.Repeat("b", 64), Service: "worker", Stream: "stdout", Stack: "test"}, 1, 77))
	query := target.Endpoint + "/loki/api/v1/query_range?query=" + url.QueryEscape(`{environment="1",stack="77",service="worker"} |= "sample-`+unique+`"`)
	request := func(tenant string) string {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, query, nil)
		require.NoError(t, err)
		req.Header.Set("X-Scope-OrgID", tenant)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, 200, resp.StatusCode, string(data))
		return string(data)
	}
	for range 24 {
		if strings.Contains(request(target.Tenant), "sample-"+unique) {
			require.NotContains(t, request("other-review"), "sample-"+unique)
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("event not found, live=%v failed=%v", a.Live(), a.Failed())
}

func TestLokiBearerFile(t *testing.T) {
	binary := os.Getenv("TEST_VECTOR_BINARY")
	if binary == "" {
		t.Skip("set TEST_VECTOR_BINARY for integration coverage")
	}
	var ok atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/loki/api/v1/push" && r.Header.Get("X-Scope-OrgID") == "portainer-review" && r.Header.Get("Authorization") == "Bearer sample-local-only" {
			ok.Store(true)
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	targets, err := ParseLoki(sampleLoki)
	require.NoError(t, err)
	target := targets[1]
	target.Endpoint = server.URL
	target.TokenFile = t.TempDir() + "/test-token"
	require.NoError(t, os.WriteFile(target.TokenFile, []byte("sample-local-only\n"), 0600))
	require.NoError(t, os.Chmod(target.TokenFile, 0644))
	_, err = target.Start(t.Context(), binary)
	require.ErrorIs(t, err, ErrStorage)
	require.NoError(t, os.Chmod(target.TokenFile, 0600))
	writer, err := target.Start(t.Context(), binary)
	require.NoError(t, err)
	require.NoError(t, writer.Search(Event{Time: time.Now().UTC(), Message: "test", Stream: "stdout"}, 1, 0))
	writer.Close(true)
	select {
	case <-writer.done:
	case <-time.After(8 * time.Second):
		t.Fatal("Vector did not flush")
	}
	require.True(t, ok.Load())
}

func TestLokiFilterLifecycle(t *testing.T) {
	c := Config{}
	change := Change{Action: "start-search", Actor: 1, SourceID: "s", Name: "Search", Binding: "approved", ApprovedBinding: "approved", Definition: Definition{Service: "postgres", Parser: "postgres", Filter: &Filter{"AND", []Condition{{"app.user", "equals", "app_a"}}}}}
	apply := func(ch Change) error { ch.Version = c.Version; return c.apply(ch, "db", []string{"postgres"}, true) }
	invalid := change
	invalid.Definition.Parser = "auto"
	require.ErrorIs(t, apply(invalid), ErrInvalid)
	require.NoError(t, apply(change))
	require.Equal(t, change.Definition.Filter, c.Rules[0].Definition.Filter)
	wide := change
	wide.Definition = Definition{}
	require.ErrorIs(t, apply(wide), ErrInvalid)
	id := c.Rules[0].ID
	require.NoError(t, apply(Change{Action: "stop", Actor: 1, SourceID: "s", ID: id}))
	invalid.Definition = Definition{Service: "postgres"}
	require.ErrorIs(t, apply(invalid), ErrInvalid)
	change.Definition.Filter = &Filter{"OR", []Condition{{"app.user", "equals", "other"}}}
	require.NoError(t, apply(change))
	require.Len(t, c.Rules, 1)
	require.Equal(t, id, c.Rules[0].ID)
	require.Equal(t, 2, c.Rules[0].Version)
	require.Equal(t, change.Definition.Filter, c.Rules[0].Definition.Filter)
}

func TestLokiFilterProjection(t *testing.T) {
	bin := os.Getenv("TEST_VECTOR_BINARY")
	if bin == "" {
		t.Skip("set TEST_VECTOR_BINARY")
	}
	engine := NewFilterEngine(t.Context(), bin)
	var buf bytes.Buffer
	a := Archive{input: &captureBuffer{&buf}, done: make(chan struct{})}
	d := Definition{Parser: "postgres", Filter: &Filter{"AND", []Condition{{"app.user", "equals", "app_a"}, {"app.application_name", "equals", "app-a"}, {"app.event_action", "regex", "^(SELECT|UPDATE)$"}}}}
	send := func(raw string) error {
		return a.SearchWithFilter(t.Context(), Event{Message: raw, Service: "postgres", ContainerID: "real", Stream: "stdout"}, 1, 4, d, engine)
	}
	base := `{"timestamp":"2026-12-13 07:30:53.150 UTC","application_name":"app-a","error_severity":"ERROR","statement":"SELECT 1/0;","container_id":"fake","detail":"hidden",`
	require.ErrorIs(t, send(base+`"user":"app_b"}`), ErrFiltered)
	require.ErrorIs(t, send("bad"), ErrMalformed)
	require.ErrorIs(t, send(strings.Replace(base, "app-a", "app-b", 1)+`"user":"app_a"}`), ErrFiltered)
	require.Empty(t, buf.Bytes())
	require.NoError(t, send(base+`"user":"app_a"}`))
	var output map[string]string
	require.NoError(t, json.Unmarshal(buf.Bytes(), &output))
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(output["message"]), &record))
	require.Equal(t, "app_a", record["user"])
	require.Equal(t, "error", record["level"])
	require.Equal(t, "error", record["status"])
	require.Equal(t, "SELECT", record["event_action"])
	require.Equal(t, "SELECT 1/0;", record["query_string"])
	require.Equal(t, "2026-12-13T07:30:53.150Z", record["datetime"])
	require.Equal(t, "real", record["container_id"])
	require.NotContains(t, record, "detail")
	buf.Reset()
	d = Definition{Parser: "json", Filter: &Filter{"OR", []Condition{{"app.http.path", "contains", "/orders"}, {"app.http.code", "equals", "500"}}}}
	require.ErrorIs(t, send(`{"message":"excluded"}`), ErrFiltered)
	require.NoError(t, send(`{"http":{"path":"/orders/1"},"message":"visible"}`))
	require.Contains(t, buf.String(), "visible")
	require.NotContains(t, buf.String(), "orders")
}

func TestStartSearchRejectsDuplicateActiveRuleAcrossDestinations(t *testing.T) {
	c := Config{
		Destinations: []Destination{
			{ID: "dest-1", Name: "Loki A", Kind: "Loki"},
			{ID: "dest-2", Name: "Loki B", Kind: "Loki"},
		},
		SearchBindings: map[string]string{
			"dest-1": "fp-1",
			"dest-2": "fp-2",
		},
		Rules: []Rule{
			{
				ID:         "stopped-first",
				SourceID:   "stack/1/100",
				EnabledBy:  0,
				Version:    1,
				Definition: Definition{Service: "api", DestinationID: "dest-1", Parser: "auto", Stream: "both", Format: Format{Codec: "JSONL"}},
			},
			{
				ID:         "active-second",
				SourceID:   "stack/1/100",
				EnabledBy:  1,
				Version:    1,
				Definition: Definition{Service: "api", DestinationID: "dest-2", Parser: "auto", Stream: "both", Format: Format{Codec: "JSONL"}},
			},
		},
	}
	err := c.startSearch(Change{
		Action:          "start-search",
		Actor:           1,
		SourceID:        "stack/1/100",
		Name:            "Loki A",
		Binding:         "fp-1",
		ApprovedBinding: "fp-1",
		Definition:      Definition{Service: "api", Parser: "auto"},
	}, "shop", []string{"api"}, true)
	require.ErrorIs(t, err, ErrInvalid)
	require.Zero(t, c.Rules[0].EnabledBy)
}
