package logexport

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const textExample = `[2026-04-05T12:15:18.456Z] [WARN] 203.0.113.9:80 user=app_a status=500 trace.id=abc-123 note="hello world" message='deadline exceeded' token=omit`

func TestSampleTextFields(t *testing.T) {
	s, err := SampleEvent(Event{Message: textExample}, "text")
	require.NoError(t, err)
	require.Equal(t, "text", s.Parser)
	require.Equal(t, "2026-04-05T12:15:18.456Z", s.Fields["app.timestamp"])
	require.Equal(t, "WARN", s.Fields["app.level"])
	require.Equal(t, "WARN", s.Fields["level"])
	require.Equal(t, "203.0.113.9", s.Fields["app.client_ip"])
	require.Equal(t, "app_a", s.Fields["app.user"])
	require.Equal(t, "500", s.Fields["app.status"])
	require.Equal(t, "abc-123", s.Fields["app.trace_id"])
	require.Equal(t, "hello world", s.Fields["app.note"])
	require.Equal(t, "deadline exceeded", s.Fields["app.message"])
	require.Equal(t, strings.Replace(textExample, "omit", "[REDACTED]", 1), s.Fields["message"])
	require.NotContains(t, s.Fields, "app.token")
	require.Empty(t, s.Raw)

	s, err = SampleEvent(Event{Message: `"INFO token=omit"`}, "text")
	require.NoError(t, err)
	require.Equal(t, `"INFO token=[REDACTED]"`, s.Fields["message"])

	s, err = SampleEvent(Event{Message: "{worker} id=11"}, "text")
	require.NoError(t, err)
	require.Equal(t, "{worker} id=11", s.Fields["message"])
	require.Equal(t, "11", s.Fields["app.id"])
}

func TestTextFieldLimits(t *testing.T) {
	var line strings.Builder
	for i := range 66 {
		fmt.Fprintf(&line, "key%d=v ", i)
	}
	app := textFields(line.String())
	require.Len(t, app, 64)
	require.Equal(t, "v", app["key63"])
	require.NotContains(t, app, "key64")
	require.Empty(t, textFields("id=ok "+strings.Repeat("a", textSampleLimit)))
}

func TestTextNormalizedNames(t *testing.T) {
	line := `INFO request-id=old,request.id=new level=warn empty="" message="hi \"quoted\" text" __proto__=bad constructor=ignored auth_token=omit`
	require.Equal(t, map[string]any{
		"level": "warn", "empty": "", "request_id": "new", "message": `hi \"quoted\" text`,
	}, textFields(line))
}

func TestSampleTextParserSuggestion(t *testing.T) {
	const line = `{"message":"request","code":201}`
	sample, err := SampleEvent(Event{Message: line}, "text")
	require.NoError(t, err)
	require.Equal(t, "json", sample.Parser)
	require.Equal(t, line, sample.Raw)
	sample, err = SampleEvent(Event{Message: accessExample}, "text")
	require.NoError(t, err)
	require.Equal(t, "access", sample.Parser)
	require.Equal(t, strings.Replace(accessExample, "token=omit", "[REDACTED]", 1), sample.Raw)

	for _, line := range []string{
		`{"\u0074oken":"omit"}`,
		`{"nested":{"password":"omit"}}`,
		`{"message":"\u0074oken=omit"}`,
		`{"message":"` + strings.Repeat("a", textSampleLimit) + `"}`,
	} {
		sample, err = SampleEvent(Event{Message: line}, "text")
		require.NoError(t, err)
		require.True(t, sample.Limited)
		require.Empty(t, sample.Raw)
	}
}

func TestTextMessageOnlySkipsDiscovery(t *testing.T) {
	r := testCollectorRoute()
	d := &r.Rule.Definition
	d.Parser = "text"
	d.Filter = nil
	d.Format.Fields = []Field{
		{Name: "message", Source: "message", Type: "string", Enabled: true},
		{Name: "user", Source: "app.user", Type: "string", Enabled: false},
	}
	e := Event{Message: "message=hello user=a"}
	app, err := d.filteredInput(e, nil)
	require.NoError(t, err)
	require.Nil(t, app)
	code, err := r.program()
	require.NoError(t, err)
	require.NotContains(t, code, "parse_regex_all")
	d.Format.Fields[1].Enabled = true
	data, err := d.Encode(e)
	require.NoError(t, err)
	require.JSONEq(t, `{"message":"message=hello user=a","user":"a"}`, string(data))
}
