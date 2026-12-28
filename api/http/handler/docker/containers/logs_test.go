package containers

import (
	"net/http/httptest"
	"testing"

	"github.com/portainer/portainer/api/docker/containerlogs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseLogQuery(t *testing.T) {
	t.Parallel()

	query, err := parseLogQuery(httptest.NewRequest("GET", "/logs", nil))
	require.NoError(t, err)
	assert.Equal(t, containerlogs.Query{Limit: defaultLogLimit}, query)

	query, err = parseLogQuery(httptest.NewRequest("GET", "/logs?since=2026-12-27T10:00:00.000000001Z&until=2026-12-27T18:00:00%2B07:00&keyword=%21health&limit=2000&context=3&order=oldest", nil))
	require.NoError(t, err)
	assert.Equal(t, 1, query.Since.Nanosecond())
	assert.Equal(t, 11, query.Until.UTC().Hour())
	assert.Equal(t, "!health", query.Keyword)
	assert.Equal(t, 2000, query.Limit)
	assert.Equal(t, 3, query.Context)
	assert.True(t, query.OldestFirst)

	for _, raw := range []string{
		"since=yesterday",
		"since=1969-01-01T00:00:00Z",
		"since=2026-12-27T10:00:00Z&until=2026-12-27T10:00:00Z",
		"keyword=a%0Ab",
		"limit=0",
		"limit=5001",
		"limit=all",
		"context=21",
		"context=-1",
		"order=random",
	} {
		_, err := parseLogQuery(httptest.NewRequest("GET", "/logs?"+raw, nil))
		assert.Error(t, err, raw)
	}
}
