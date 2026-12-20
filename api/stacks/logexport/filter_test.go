package logexport

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestArchiveFilterValidationAndHistory(t *testing.T) {
	d := sampleDefinition()
	d.Path = "logs"
	d.TemplateID = "application"
	d.DestinationID = "local"
	d.Filter = &Filter{Mode: "AND", Conditions: []Condition{{"app.user", "equals", "app_a"}}}
	c := Config{Destinations: []Destination{{"local", "host", "Host"}}}
	change := Change{SourceID: "stack", Action: "save", Definition: d}
	require.NoError(t, c.apply(change, "a", nil, false))
	change.ID = c.Rules[0].ID
	change.Version = c.Version
	change.Definition.Filter = nil
	require.NoError(t, c.apply(change, "a", nil, false))
	require.Nil(t, c.Rules[0].Definition.Filter)
	require.Equal(t, d.Filter, c.Rules[0].Previous.Filter)
	for _, f := range []Filter{
		{"X", d.Filter.Conditions}, {"AND", nil}, {"OR", make([]Condition, 9)},
		{"AND", []Condition{{"app.a", "none", "a"}}},
		{"AND", []Condition{{"message", "contains", "hey"}}},
		{"AND", []Condition{{"app.a.b.c.d.e.f", "equals", "x"}}},
		{"AND", []Condition{{"app.password", "equals", "x"}}},
		{"AND", []Condition{{"app.a", "regex", "["}}},
		{"AND", []Condition{{"app.a", "contains", ""}}},
		{"AND", []Condition{{"app.a", "contains", strings.Repeat("a", 257)}}},
	} {
		change.Version = c.Version
		change.Definition.Filter = &f
		require.ErrorIs(t, c.apply(change, "a", nil, true), ErrInvalid)
	}
	d.Parser = "text"
	require.NoError(t, d.ValidateFilter())
	d.Parser = "auto"
	require.ErrorIs(t, d.ValidateFilter(), ErrInvalid)
}
func TestPostgresJSONLog(t *testing.T) {
	d := Definition{Parser: "postgres", Format: Format{Codec: "JSONL"}}
	for _, name := range []string{"datetime", "event_action", "query_string", "status", "user"} {
		d.Format.Fields = append(d.Format.Fields, Field{Enabled: true, Name: name, Source: "app." + name, Type: "string"})
	}
	base := `{"user":"app_a","timestamp":"2026-12-13 07:30:53.157 UTC",`
	for _, tc := range []struct{ input, want string }{
		{`"error_severity":"LOG","message":"duration: 0.57 ms  statement: SELECT 1;"}`, `{"datetime":"2026-12-13T07:30:53.157Z","event_action":"SELECT","query_string":"SELECT 1;","status":"success","user":"app_a"}`},
		{`"ps":"UPDATE","error_severity":"LOG","message":"duration: 1.0 ms  execute <unnamed>: UPDATE counters SET hits = $1"}`, `{"datetime":"2026-12-13T07:30:53.157Z","event_action":"UPDATE","query_string":"UPDATE counters SET hits = $1","status":"success","user":"app_a"}`},
		{`"error_severity":"ERROR","state_code":"22012","statement":"SELECT 1/0;"}`, `{"datetime":"2026-12-13T07:30:53.157Z","event_action":"SELECT","query_string":"SELECT 1/0;","status":"error","user":"app_a"}`},
		{`"error_severity":"LOG","message":"statement: SELECT 1;"}`, ""},
		{`"error_severity":"LOG","message":"duration: 4 ms  bind <unnamed>: SELECT 1;"}`, ""},
		{`"error_severity":"ERROR","message":"invalid session"}`, ""},
	} {
		line, err := d.Encode(Event{Message: base + tc.input})
		if tc.want == "" {
			require.ErrorIs(t, err, ErrFiltered)
			continue
		}
		require.NoError(t, err)
		require.JSONEq(t, tc.want, string(line))
	}
}
func TestVectorFilterUnavailable(t *testing.T) {
	d := sampleDefinition()
	d.Filter = &Filter{"AND", []Condition{{"app.user", "equals", "a"}}}
	event := Event{Message: `{"user":"a"}`}
	_, err := d.Encode(event)
	require.ErrorIs(t, err, ErrFilterEngine)
	_, err = d.EncodeWithFilter(event, NewFilterEngine(t.Context(), "/invalid/path"))
	require.ErrorIs(t, err, ErrFilterEngine)
}
func TestVectorFilterDecisions(t *testing.T) {
	binary := os.Getenv("TEST_VECTOR_BINARY")
	if binary == "" {
		t.Skip("set TEST_VECTOR_BINARY")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	engine := NewFilterEngine(ctx, binary)
	d := sampleDefinition()
	d.Filter = &Filter{"AND", []Condition{
		{"app.user", "equals", "app_a"}, {"app.name", "contains", "app-"}, {"app.nested.code", "regex", `^2\d\d$`}, {"app.done", "equals", "false"},
	}}
	require.NoError(t, engine.Check(d))
	for _, tc := range []struct {
		mode, raw string
		keep      bool
	}{
		{"AND", `{"user":"app_a","name":"test-app-a","nested":{"code":200},"done":false}`, true},
		{"AND", `{"user":"app_b","name":"app-a","nested":{"code":200},"done":false}`, false},
		{"AND", `{"user":"app_a","name":"app-a","nested":{"code":500},"done":false}`, false},
		{"OR", `{"user":null,"done":null}`, false},
		{"OR", `{"nested":{"code":204}}`, true},
		{"OR", `{"name":"test-app-x"}`, true},
		{"OR", `{"name":"APP-A","user":{"other":"app_a"}}`, false},
	} {
		d.Filter.Mode = tc.mode
		row, err := d.EncodeWithFilter(Event{Message: tc.raw}, engine)
		if !tc.keep {
			require.ErrorIs(t, err, ErrFiltered)
			require.Empty(t, row)
			continue
		}
		require.NoError(t, err)
		require.NotContains(t, string(row), "app_a")
	}
	d.Filter = &Filter{"AND", []Condition{{"app.name", "equals", `${HOME} " || true`}}}
	_, err := d.EncodeWithFilter(Event{Message: `{"name":"${HOME} \" || true"}`}, engine)
	require.NoError(t, err)
	d.Filter = &Filter{"AND", []Condition{{"app.name", "regex", "^$"}}}
	for _, raw := range []string{`{}`, `{"name":null}`} {
		_, err = d.EncodeWithFilter(Event{Message: raw}, engine)
		require.ErrorIs(t, err, ErrFiltered)
	}
	_, err = d.EncodeWithFilter(Event{Message: `{"name":""}`}, engine)
	require.NoError(t, err)
	d.Filter = &Filter{"OR", []Condition{{"app.name", "equals", "yes"}, {"app.name", "regex", "["}}}
	_, err = d.EncodeWithFilter(Event{Message: `{"name":"yes"}`}, engine)
	require.ErrorIs(t, err, ErrInvalid)
	d.Filter = &Filter{"AND", []Condition{{"app.name", "equals", "yes"}}}
	var wg sync.WaitGroup
	for i := range 48 {
		wg.Go(func() {
			raw := `{"name":"yes"}`
			if i%2 == 1 {
				raw = `{"name":"no"}`
			}
			_, err := d.EncodeWithFilter(Event{Message: raw}, engine)
			if (i%2 == 0 && err != nil) || (i%2 == 1 && !errors.Is(err, ErrFiltered)) {
				t.Errorf("wrong decision for %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	cancel()
	require.ErrorIs(t, engine.Check(d), ErrFilterEngine)
}

func TestFilterTimeoutDoesNotExport(t *testing.T) {
	path := t.TempDir() + "/stalled"
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexec /bin/sleep 12\n"), 0700))
	d := sampleDefinition()
	d.Filter = &Filter{"AND", []Condition{{"app.user", "equals", "a"}}}
	row, err := d.EncodeWithFilter(Event{Message: `{"user":"a"}`}, NewFilterEngine(t.Context(), path))
	require.ErrorIs(t, err, ErrFilterEngine)
	require.Empty(t, row)
}
