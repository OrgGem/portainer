package stacks

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestCollectorDeliveryAdminOnly(t *testing.T) {
	h := Handler{}
	for _, edit := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		denied := h.collectorProbe(httptest.NewRecorder(), req, edit)
		require.Equal(t, http.StatusForbidden, denied.StatusCode)
		req = req.WithContext(security.StoreRestrictedRequestContext(req, &security.RestrictedRequestContext{IsAdmin: false}))
		require.Equal(t, http.StatusForbidden, h.collectorProbe(httptest.NewRecorder(), req, edit).StatusCode)
		req = req.WithContext(security.StoreRestrictedRequestContext(req, &security.RestrictedRequestContext{IsAdmin: true}))
		require.Equal(t, http.StatusBadRequest, h.collectorProbe(httptest.NewRecorder(), req, edit).StatusCode)
	}
}

func TestCollectorJSONFileSegments(t *testing.T) {
	segment := func(driver, size string) int64 {
		return jsonFileSegment(container.LogConfig{Type: driver, Config: map[string]string{"max-size": size}})
	}
	for _, size := range []string{"", "-1", "bad", "0"} {
		require.Zero(t, segment("json-file", size))
	}
	require.Zero(t, segment("local", "10k"))
	small, large := segment("json-file", "10k"), segment("json-file", "8m")
	require.EqualValues(t, 10*1024, small)
	require.EqualValues(t, 8<<20, large)
	route := func(id string, size int64) logexport.CollectorRoute {
		return logexport.CollectorRoute{Rule: logexport.Rule{ID: id}, JSONFileSegmentBytes: size}
	}
	routes := []logexport.CollectorRoute{route("a", large), route("b", large), route("a", small), route("a", 0), route("c", 0)}
	applied := confirmRevision(collectorStatus{}, "first", "generation", 1, routes, false)
	require.Equal(t, map[string]int64{"a": small, "b": large}, applied.JSONFileSegments)
	rollback := confirmRevision(applied, "second", "generation", 2, nil, true)
	require.Equal(t, applied.JSONFileSegments, rollback.JSONFileSegments)
	empty := confirmRevision(applied, "second", "generation", 3, nil, false)
	require.Empty(t, empty.JSONFileSegments)
}
