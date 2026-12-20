package logexport

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const elasticCatalog = `[{"EnvironmentID":2,"Name":"Index","Endpoint":"https://logs.example.org","IndexPrefix":"orders"}]`

func TestElasticCatalogAndScope(t *testing.T) {
	catalog, err := ParseElasticsearch(elasticCatalog)
	require.NoError(t, err)
	for _, invalid := range []string{
		strings.Replace(elasticCatalog, "https:", "http:", 1),
		strings.Replace(elasticCatalog, "logs.example.org", "localhost", 1),
		strings.Replace(elasticCatalog, "logs.example.org", "es.localhost", 1),
		strings.Replace(elasticCatalog, "logs.example.org", "127.1", 1),
		strings.Replace(elasticCatalog, "logs.example.org", "2130706433", 1),
		strings.Replace(elasticCatalog, "logs.example.org", "0x7f000001", 1),
		strings.Replace(elasticCatalog, "logs.example.org", "0177.0.0.1", 1),
		strings.Replace(elasticCatalog, "logs.example.org", "[::ffff:127.0.0.1]", 1),
		strings.Replace(elasticCatalog, "logs.example.org", "169.254.169.254", 1),
		strings.Replace(elasticCatalog, "logs.example.org", "user@logs.example.org", 1),
		strings.Replace(elasticCatalog, "orders", "{{ id }}", 1),
		strings.Replace(elasticCatalog, "orders", "../other", 1),
		strings.Replace(elasticCatalog, "IndexPrefix", "TokenFile", 1),
		elasticCatalog[:len(elasticCatalog)-1] + "," + elasticCatalog[1:],
	} {
		_, err := ParseElasticsearch(invalid)
		require.ErrorIs(t, err, ErrInvalid, invalid)
	}
	target := catalog[2]
	c := Config{}
	change := Change{Action: "start-search", SourceID: "stack/3/20", Name: "Index", Actor: 1, Binding: target.Fingerprint(), Kind: ElasticKind, Definition: Definition{Parser: "postgres", Filter: testCollectorRoute().Rule.Definition.Filter}}
	require.ErrorIs(t, c.apply(change, "pg", nil, true), ErrInvalid)
	change.ApprovedBinding = change.Binding
	require.ErrorIs(t, c.apply(change, "pg", nil, false), ErrInvalid)
	require.NoError(t, c.apply(change, "pg", nil, true))
	require.True(t, c.ElasticRule(c.Rules[0]))
	change.Name, change.Kind, change.Version = "Loki", "Loki", 1
	change.Binding, change.ApprovedBinding = "loki", "loki"
	require.NoError(t, c.apply(change, "pg", nil, true))
	require.Len(t, c.Rules, 2)
	require.False(t, c.ElasticRule(c.Rules[1]))
	r := testCollectorRoute()
	r.Elastic = &target
	r.Rule.Definition.Format = Format{Codec: "JSONL"}
	r.Storage = &CollectorStorage{Elasticsearch: &QueuePolicy{DiskMiB: 300, WhenFull: "block"}}
	raw, err := CollectorConfig([]CollectorRoute{r})
	require.NoError(t, err)
	require.Contains(t, string(raw), "orders-env-2-%Y.%m.%d")
	require.Contains(t, string(raw), `"max_size":314572800`)
	target.EnvironmentID = 1
	require.NotEqual(t, target.Fingerprint(), c.SearchBindings[c.Rules[0].Definition.DestinationID])
	_, err = CollectorConfig([]CollectorRoute{r})
	require.ErrorIs(t, err, ErrInvalid)
}

func TestVectorElasticsearchBulk(t *testing.T) {
	route := testCollectorRoute()
	route.Rule.Definition.Format = Format{Codec: "JSONL"}
	doc := vectorElasticDocument(t, route, postgresBulkInput)
	require.Equal(t, "app_a", doc["user"])
	require.Equal(t, "SELECT 1", doc["query_string"])
}

const postgresBulkInput = `{"timestamp":"2026-12-03 12:20:20.233 UTC","error_severity":"LOG","user":"app_a","message":"duration: 1 ms  statement: SELECT 1","private":"discard-me"}`

func vectorElasticDocument(t *testing.T, route CollectorRoute, line string) map[string]any {
	t.Helper()
	bin := os.Getenv("TEST_VECTOR_BINARY")
	if bin == "" {
		t.Skip("set TEST_VECTOR_BINARY")
	}
	catalog, err := ParseElasticsearch(elasticCatalog)
	require.NoError(t, err)
	target := catalog[2]
	auth := ""
	if len(route.Rule.Definition.Format.Fields) > 0 {
		target.KeyID = "cfcb2c67-73d9-44c1-a363-51e3510b04ce"
		auth = "ApiKey dummy-test-key"
	}
	route.Elastic = &target
	cfg, err := CollectorConfig([]CollectorRoute{route})
	require.NoError(t, err)
	if target.KeyID != "" {
		keyFile := t.TempDir() + "/elastic.json"
		require.NoError(t, os.WriteFile(keyFile, []byte(`{"key":"dummy-test-key"}`), 0600))
		path := "/config/elastic-" + target.KeyID + ".json"
		require.Contains(t, string(cfg), path)
		cfg = bytes.ReplaceAll(cfg, []byte(path), []byte(keyFile))
	}
	file := t.TempDir() + "/config.json"
	require.NoError(t, os.WriteFile(file, cfg, 0600))
	out, err := exec.CommandContext(t.Context(), bin, "validate", "--no-environment", file).CombinedOutput()
	require.NoError(t, err, string(out))
	require.NotContains(t, string(out), "E620")
	type request struct{ method, path, body, authorization string }
	received := make(chan request, 5)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reader io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			z, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			defer z.Close()
			reader = z
		}
		b, _ := io.ReadAll(reader)
		received <- request{r.Method, r.URL.Path, string(b), r.Header.Get("Authorization")}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"took":1,"errors":false,"items":[{"index":{"status":201}}]}`)
	}))
	defer server.Close()
	var graph map[string]any
	require.NoError(t, json.Unmarshal(cfg, &graph))
	graph["sources"] = map[string]any{"input": map[string]any{"type": "stdin", "decoding": map[string]string{"codec": "json"}}}
	graph["data_dir"] = t.TempDir()
	for _, v := range graph["sinks"].(map[string]any) {
		v.(map[string]any)["endpoints"] = []string{server.URL}
	}
	for _, v := range graph["transforms"].(map[string]any) {
		x := v.(map[string]any)
		x["inputs"] = []string{"input"}
		x["source"] = ".timestamp = parse_timestamp!(.instant, format: \"%+\")\n" + x["source"].(string)
	}
	cfg, err = json.Marshal(graph)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, cfg, 0600))
	var input bytes.Buffer
	for _, msg := range []string{line, strings.Replace(line, "app_a", "app_b", 1)} {
		require.NoError(t, json.NewEncoder(&input).Encode(map[string]string{"instant": "2026-12-03T12:20:20Z", "container_id": route.Meta.ContainerID, "stream": "stdout", "message": msg}))
	}
	cmd := exec.CommandContext(t.Context(), bin, "--config", file, "--threads", "1")
	cmd.Env = []string{"VECTOR_LOG=error"}
	cmd.Stdin = &input
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	select {
	case got := <-received:
		require.Equal(t, "POST", got.method)
		require.Equal(t, "/_bulk", got.path)
		require.Equal(t, auth, got.authorization)
		rows := strings.Split(strings.TrimSpace(got.body), "\n")
		require.Len(t, rows, 2)
		var meta map[string]map[string]string
		var doc map[string]any
		require.NoError(t, json.Unmarshal([]byte(rows[0]), &meta))
		require.NoError(t, json.Unmarshal([]byte(rows[1]), &doc))
		require.Equal(t, "orders-env-2-2026.12.03", meta["index"]["_index"])
		require.NotEmpty(t, meta["index"]["_id"])
		require.Equal(t, "2026-12-03T12:20:20Z", doc["@timestamp"])
		require.NotContains(t, got.body, "discard-me")
		require.Empty(t, received)
		return doc
	case <-time.After(time.Second):
		t.Fatalf("no bulk request: %s", out)
		return nil
	}
}
