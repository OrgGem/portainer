package stacks

import (
	"bytes"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestExportNowFraming(t *testing.T) {
	def := logexport.Definition{Parser: "json", Format: logexport.Format{Codec: "CSV", Separator: ",", Fields: []logexport.Field{
		{Enabled: true, Source: "app.status", Name: "code", Type: "integer"},
		{Enabled: true, Source: "message", Name: "msg", Type: "string"},
	}}}
	read := func(emit func(logexport.Event) error) error {
		for _, message := range []string{`{"status":200,"message":"a,b"}`, "invalid", `{"status":0,"message":"ok"}`} {
			if err := emit(logexport.Event{Message: message}); err != nil {
				return err
			}
		}
		return nil
	}
	var buf bytes.Buffer
	write := func(data []byte) error { _, err := buf.Write(data); return err }
	var stats exportStats
	require.NoError(t, writeExport(def, nil, jobOptions{Header: true}, &stats, write, read))
	require.Equal(t, "code,msg\n200,\"a,b\"\n0,ok\n", buf.String())
	require.EqualValues(t, 2, stats.Rows)
	require.EqualValues(t, 1, stats.Dropped)
	require.EqualValues(t, buf.Len(), stats.Bytes)
	buf.Reset()
	def.Format.Codec = "JSONL"
	require.NoError(t, writeExport(def, nil, jobOptions{Array: true}, &exportStats{}, write, read))
	require.JSONEq(t, `[{"code":200,"msg":"a,b"},{"code":0,"msg":"ok"}]`, buf.String())
	buf.Reset()
	require.NoError(t, writeExport(def, nil, jobOptions{Array: true}, &exportStats{}, write, func(func(logexport.Event) error) error { return nil }))
	require.JSONEq(t, "[]", buf.String())
	buf.Reset()
	def.Format.Codec = "LOG"
	def.Format.Fields[0].Enabled = false
	require.NoError(t, writeExport(def, nil, jobOptions{}, &exportStats{}, write, read))
	require.Equal(t, "a,b\nok\n", buf.String())
}

func TestRuntimeRejectsUnprivilegedRequests(t *testing.T) {
	h, _, _, _ := managedFixture(t)
	for _, method := range []string{"GET", "POST"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(method, "/stacks/log-mappings/runtime?environmentId=1&ruleId=missing", "{}", false))
		require.Equal(t, 403, w.Code)
	}
}

func TestFilteredManualExport(t *testing.T) {
	binary := os.Getenv("TEST_VECTOR_BINARY")
	if binary == "" {
		t.Skip("set TEST_VECTOR_BINARY")
	}
	engine := logexport.NewFilterEngine(t.Context(), binary)
	def := logexport.Definition{Parser: "json", Filter: &logexport.Filter{Mode: "AND", Conditions: []logexport.Condition{
		{Source: "app.user", Operator: "equals", Value: "app_a"},
		{Source: "app.application_name", Operator: "regex", Value: "^app-a$"},
	}}, Format: logexport.Format{Codec: "JSONL", Fields: []logexport.Field{{Enabled: true, Name: "status", Source: "app.status", Type: "string"}}}}
	read := func(emit func(logexport.Event) error) error {
		for _, raw := range []string{`{"user":"app_b","application_name":"app-a","status":"other"}`, `{"user":"app_a","application_name":"app-a","status":"ok"}`, "invalid", `{"user":"app_a","application_name":"app-b","status":"other"}`, `{"user":"app_a","application_name":"app-a","status":"error"}`} {
			if err := emit(logexport.Event{Message: raw}); err != nil {
				return err
			}
		}
		return nil
	}
	var buf bytes.Buffer
	write := func(b []byte) error { _, err := buf.Write(b); return err }
	var stats exportStats
	require.NoError(t, writeExport(def, engine, jobOptions{Array: true}, &stats, write, read))
	require.JSONEq(t, `[{"status":"ok"},{"status":"error"}]`, buf.String())
	require.EqualValues(t, 2, stats.Rows)
	require.EqualValues(t, 2, stats.Filtered)
	require.EqualValues(t, 1, stats.Dropped)
	buf.Reset()
	def.Filter.Conditions[0].Value = "none"
	require.NoError(t, writeExport(def, engine, jobOptions{Array: true}, &exportStats{}, write, read))
	require.JSONEq(t, "[]", buf.String())
	require.ErrorIs(t, writeExport(def, nil, jobOptions{}, &exportStats{}, write, read), logexport.ErrFilterEngine)
}
