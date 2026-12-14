package stacks

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestReadLogSample(t *testing.T) {
	const stamp = "2026-12-14T09:32:00Z "
	lines := []string{`{"ip":"203.0.113.8"}`, "malformed", strings.Repeat("a", 16385), `{"ip":"203.0.113.9","token":"hidden"}`}
	source := strings.NewReader(stamp + strings.Join(lines, "\n"+stamp) + "\n")
	result, err := readLogSample(source, true, logexport.Event{Stack: "shop", Service: "api"}, "json")
	require.NoError(t, err)
	require.Len(t, result.Samples, 2)
	require.Equal(t, 2, result.Skipped)
	latest := result.Samples[0]
	require.True(t, latest.Limited)
	require.NotContains(t, latest.Fields, "app.token")
	require.Equal(t, "203.0.113.9", latest.Fields["app.ip"])
	require.Equal(t, "tty", latest.Fields["stream"])
	require.Equal(t, "api", latest.Fields["service"])
	_, err = readLogSample(strings.NewReader(strings.Repeat(stamp+"line\n", 21)), true, logexport.Event{}, "text")
	require.ErrorIs(t, err, logexport.ErrLimit)
}

func TestLogSampleScope(t *testing.T) {
	h, _, _, _ := managedFixture(t)
	h.DockerClientFactory = nil
	id := strings.Repeat("a", 64)
	for _, tc := range []struct {
		admin      bool
		source, id string
		code       int
	}{
		{false, "stack/1/0", id, 403},
		{true, "stack/1/0", id[:12], 400},
		{true, "stack/1/99", id, 409},
		{true, "container/" + strings.Repeat("b", 64), id, 400},
		{true, "container/" + id, id, 409},
	} {
		payload, err := json.Marshal(logSampleRequest{SourceID: tc.source, ContainerID: tc.id, Stream: "both", Parser: "text"})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest("POST", "/stacks/log-mappings/sample?environmentId=1", string(payload), tc.admin))
		require.Equal(t, tc.code, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
}

func TestLogMappingTracksAcknowledgedReplicas(t *testing.T) {
	stack := portainer.Stack{ID: 42, Name: "payment", Type: portainer.DockerComposeStack, EndpointID: 7, CreationDate: 10}
	items := []container.Summary{{ID: "new", Names: []string{"/api"}, Labels: map[string]string{"com.docker.compose.project": "payment", "com.docker.compose.service": "api"}}}
	e := logDetails{Sources: logSources(7, []portainer.Stack{stack}, items, false), running: map[string]bool{"new": true}, applied: map[string]bool{"rule/123/old": true},
		Config: logexport.Config{Rules: []logexport.Rule{{ID: "rule", EnabledAt: 123, EnabledBy: 1, SourceID: "stack/42/10", Definition: logexport.Definition{Service: "api"}}}}}
	require.Equal(t, "Mapping outdated", e.rows()[0].Status)
	e.applied["rule/123/new"] = true
	require.Equal(t, "Mapping outdated", e.rows()[0].Status)
	delete(e.applied, "rule/123/old")
	require.Equal(t, "Enabled", e.rows()[0].Status)
	e.running["new"] = false
	require.Equal(t, "Source unavailable", e.rows()[0].Status)
}
