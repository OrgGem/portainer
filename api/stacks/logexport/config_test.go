package logexport

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestFieldsAndSnapshots(t *testing.T) {
	field := Field{"app.http.status", "status", "integer", "0", true}
	f := Format{"CSV", ",", []Field{field}}
	require.NoError(t, f.Validate())
	for _, invalid := range []Field{{"app.bad..key", "ok", "integer", "0", true}, {"message", "__proto__", "string", "", true}, {"message", "x", "boolean", "42", true}, {"message", "x", "integer", "1.5", true}, {"message", "x", "string", "", false}} {
		require.Error(t, (Format{"CSV", ",", []Field{invalid}}).Validate())
	}
	require.Error(t, (Format{"CSV", ",", []Field{field, field}}).Validate())
	c := Config{Destinations: []Destination{{"a", "archive", "S3"}}}
	change := Change{SourceID: "stack/1/1", Action: "save", Definition: Definition{DestinationID: "a", TemplateID: "http", Stream: "both", Path: "../bad", Parser: "json", Format: f}}
	update := func() error { return c.apply(change, "api", nil, false) }
	require.ErrorIs(t, update(), ErrInvalid)
	change.Definition.Path = "app/access"
	require.NoError(t, update())
	change.Version = 1
	change.ID = c.Rules[0].ID
	change.Definition.Format.Codec = "JSONL"
	require.NoError(t, update())
	require.Equal(t, "CSV", c.Rules[0].Previous.Format.Codec)
	require.Equal(t, 2, c.Rules[0].Version)
	change.Version = 2
	change.Action = "delete"
	require.NoError(t, update())
	require.Empty(t, c.Rules)
}
