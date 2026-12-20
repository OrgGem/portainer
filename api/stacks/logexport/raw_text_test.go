package logexport

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLogFormat(t *testing.T) {
	line := Field{Source: "message", Name: "line", Type: "string", Enabled: true}
	num := Field{Source: "app.status", Name: "code", Type: "integer", Enabled: true}
	def := Definition{DestinationID: "a", TemplateID: "raw-text", Stream: "both", Path: "app/raw", Parser: "text",
		Format: Format{Codec: "LOG", Separator: ",", Fields: []Field{line}}}
	conf := Config{Destinations: []Destination{{"a", "archive", "Host"}}}
	require.NoError(t, conf.apply(Change{SourceID: "stack/1/1", Action: "save", Definition: def}, "shop", nil, false))

	for _, fields := range [][]Field{nil, {num}, {line, num}, {line, {Source: "stream", Name: "stream", Type: "string", Enabled: true}}} {
		require.ErrorIs(t, (Format{"LOG", ",", fields}).Validate(), ErrInvalid)
	}
	num.Enabled = false
	def.Format.Fields = append(def.Format.Fields, num)
	require.NoError(t, def.Format.Validate())
	for input, want := range map[string]string{
		`INFO client="hello world", status=200`: `INFO client="hello world", status=200`,
		`"hello, thế giới"`:                     "hello, thế giới",
		`""quoted""`:                            `"quoted"`,
		`"one edge`:                             `"one edge`,
		` "spaces" `:                            ` "spaces" `,
		`"@billing user=app_a token=omit"`:      "@billing user=app_a token=[REDACTED]",
		"=1+2":                                  "=1+2",
		"test\r\nsecond\tline":                  "test\\r\\nsecond\tline",
		`""`:                                    "",
	} {
		got, err := def.Encode(Event{Message: input})
		require.NoError(t, err)
		require.Equal(t, want+"\n", string(got))
	}
	_, err := def.Encode(Event{Message: strings.Repeat("\n", 131073)})
	require.ErrorIs(t, err, ErrLimit)

	def.Format.Fields[0].Source = "app.message"
	got, err := def.Encode(Event{Message: `INFO message="hello world" status=200`})
	require.NoError(t, err)
	require.Equal(t, "hello world\n", string(got))

	def.Parser = "json"
	got, err = def.Encode(Event{Message: `{"message":"\"first\nsecond\""}`})
	require.NoError(t, err)
	require.Equal(t, "first\\nsecond\n", string(got))
	def.Format.Fields[0].Default = `"missing"`
	got, err = def.Encode(Event{Message: "{}"})
	require.NoError(t, err)
	require.Equal(t, "missing\n", string(got))
}
