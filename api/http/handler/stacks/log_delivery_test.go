package stacks

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/portainer/portainer/api/http/security"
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
