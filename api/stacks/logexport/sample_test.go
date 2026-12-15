package logexport

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const accessExample = `203.0.113.8 - - [14/Dec/2026:10:21:36 +0000] "GET /orders?token=omit HTTP/1.1" 200 642 "-" "Example"`

func TestAccessOutput(t *testing.T) {
	d := testCollectorRoute().Rule.Definition
	d.Filter = nil
	d.Parser = "access"
	d.Format.Fields = []Field{
		{Source: "app.client_ip", Name: "ip", Type: "string", Enabled: true},
		{Source: "app.path", Name: "path", Type: "string", Enabled: true},
		{Source: "app.status", Name: "status", Type: "integer", Enabled: true},
	}
	require.NoError(t, d.Format.Validate())
	input := Event{Message: strings.Replace(accessExample, "203.0.113.8", "2001:db8::1", 1)}
	preview, err := SampleEvent(input, "text")
	require.NoError(t, err)
	require.Equal(t, "access", preview.Parser)
	require.Equal(t, "2001:db8::1", preview.Fields["app.client_ip"])
	require.NotContains(t, preview.Fields, "app.token")
	require.Nil(t, preview.Fields["message"])
	body, err := d.Encode(input)
	require.NoError(t, err)
	require.JSONEq(t, `{"ip":"2001:db8::1","path":"/orders","status":200}`, string(body))
	_, err = d.Encode(Event{Message: "unrecognized"})
	require.ErrorIs(t, err, ErrMalformed)
}

func TestSampleDiscovery(t *testing.T) {
	s, err := SampleEvent(Event{ContainerID: "docker", Message: `{"client":{"ip":"203.0.113.8","token":"omit"},"extra":[1],"message":"password=omit","status":201,"request_id":9223372036854775807}`}, "text")
	require.NoError(t, err)
	require.Equal(t, "json", s.Parser)
	require.True(t, s.Limited)
	require.Equal(t, "docker", s.Fields["container_id"])
	require.Equal(t, "203.0.113.8", s.Fields["app.client.ip"])
	require.NotContains(t, s.Fields, "app.client.token")
	require.Equal(t, "password=[REDACTED]", s.Fields["message"])
	require.Equal(t, "9223372036854775807", s.Fields["app.request_id"])
	require.EqualValues(t, 201, s.Fields["app.status"])
	_, err = SampleEvent(Event{Message: `{"message":"not a statement"}`}, "postgres")
	require.ErrorIs(t, err, ErrFiltered)
}

func TestSamplePlainTextLeadingBraceFallback(t *testing.T) {
	// Plain text starting with '{' must fall back to text when JSON parsing fails.
	plain, err := SampleEvent(Event{ContainerID: "c1", Message: "{worker-1} started"}, "text")
	require.NoError(t, err)
	require.Equal(t, "text", plain.Parser)
	require.Equal(t, "{worker-1} started", plain.Fields["message"])

	// Explicit JSON parser still rejects malformed JSON.
	_, err = SampleEvent(Event{ContainerID: "c1", Message: "{worker-1} started"}, "json")
	require.ErrorIs(t, err, ErrMalformed)

	// Valid JSON under Plain text still auto-detects as json.
	auto, err := SampleEvent(Event{ContainerID: "c1", Message: `{"level":"info","message":"ready"}`}, "text")
	require.NoError(t, err)
	require.Equal(t, "json", auto.Parser)
	require.Equal(t, "ready", auto.Fields["message"])
}
