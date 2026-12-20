package logexport

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestElasticScopeLifecycle(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	fields := Format{Codec: "JSONL", Separator: ",", Fields: []Field{
		{Source: "app.status", Name: "http_status", Type: "integer", Enabled: true},
	}}
	c := Config{}
	apply := func(change Change) error {
		change.Version = c.Version
		return c.apply(change, "shop", []string{"api", "db"}, true)
	}
	change := Change{
		Action: "start-search", Kind: ElasticKind, SourceID: "stack/1/2", Actor: 1,
		Name: "Archive", Binding: "elastic", ApprovedBinding: "elastic",
		Definition: Definition{Service: "api", Parser: "text", Format: fields, ContainerIDs: []string{b, a},
			DestinationID: "ignored", Path: "ignored", Stream: "stdout", TemplateID: "ignored"},
	}
	require.NoError(t, apply(change))
	require.Len(t, c.Rules, 1)
	rule := c.Rules[0]
	require.Equal(t, Definition{Service: "api", Parser: "text", Format: fields, ContainerIDs: []string{a, b},
		DestinationID: c.Destinations[0].ID, TemplateID: "elasticsearch", Stream: "both"}, rule.Definition)
	require.Equal(t, []string{b, a}, change.Definition.ContainerIDs)
	stop := Change{Action: "stop", ID: rule.ID, Actor: 1, SourceID: change.SourceID}
	require.NoError(t, apply(stop))
	implicit := change
	implicit.Definition = Definition{Service: "api"}
	require.ErrorIs(t, apply(implicit), ErrInvalid)
	change.Definition.ContainerIDs = []string{a, b}
	require.NoError(t, apply(change))
	require.Equal(t, 1, c.Rules[0].Version, "order-only selections do not change the scope")
	require.NoError(t, apply(stop))
	change.Definition.ContainerIDs = []string{b}
	require.NoError(t, apply(change))
	require.Len(t, c.Rules, 1)
	require.Equal(t, 2, c.Rules[0].Version)
	require.True(t, c.Rules[0].Definition.IncludesContainer(b))
	require.False(t, c.Rules[0].Definition.IncludesContainer(a))
}

func TestRejectInvalidElasticScope(t *testing.T) {
	id := strings.Repeat("a", 64)
	change := Change{Action: "start-search", Kind: ElasticKind, SourceID: "stack/1/2", Actor: 1,
		Name: "Archive", Binding: "elastic", ApprovedBinding: "elastic"}
	many := make([]string, 33)
	for i := range many {
		many[i] = fmt.Sprintf("%064x", i)
	}
	apply := func(input Change) error { return (&Config{}).apply(input, "shop", nil, true) }
	for _, ids := range [][]string{{id[:12]}, {strings.ToUpper(id)}, {"web-1"}, {""}, {id, id}, many} {
		change.Definition.ContainerIDs = ids
		require.ErrorIs(t, apply(change), ErrInvalid)
	}
	change.Definition.ContainerIDs = many[:32]
	require.NoError(t, apply(change))
	change.Definition.ContainerIDs = []string{id}
	change.SourceID = "container/" + id
	require.ErrorIs(t, apply(change), ErrInvalid)
	change.SourceID = "stack/1/2"
	change.Kind = "Loki"
	require.ErrorIs(t, apply(change), ErrInvalid)
	change.Action, change.Kind = "destination", "Host"
	require.ErrorIs(t, apply(change), ErrInvalid)
}

func TestElasticScopeOverlap(t *testing.T) {
	base := Change{Action: "start-search", Kind: ElasticKind, SourceID: "stack/1/2", Actor: 1,
		Name: "Archive", Binding: "elastic", ApprovedBinding: "elastic"}
	for _, restricted := range []Definition{
		{ContainerIDs: []string{strings.Repeat("a", 64)}},
		{Parser: "json", Format: Format{Codec: "JSONL", Separator: ",", Fields: []Field{{Source: "app.user", Name: "user", Type: "string", Enabled: true}}}},
		{Parser: "text", Format: Format{Codec: "JSONL", Separator: ",", Fields: []Field{{Source: "app.status", Name: "status", Type: "integer", Enabled: true}}}},
	} {
		for _, wideFirst := range []bool{true, false} {
			c := Config{}
			apply := func(change Change) error {
				change.Version = c.Version
				return c.apply(change, "shop", []string{"api", "db"}, true)
			}
			wide, service := base, base
			restricted.Service = "api"
			service.Definition = restricted
			if wideFirst {
				require.NoError(t, apply(wide))
				require.ErrorIs(t, apply(service), ErrInvalid)
			} else {
				require.NoError(t, apply(service))
				require.ErrorIs(t, apply(wide), ErrInvalid)
				other := base
				other.Definition.Service = "db"
				require.NoError(t, apply(other), "separate services can still have different mappings")
			}
		}
	}
}
