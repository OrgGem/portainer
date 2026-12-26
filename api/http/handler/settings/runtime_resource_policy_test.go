package settings

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/internal/testhelpers"
	"github.com/stretchr/testify/require"
)

func TestRuntimeResourcePolicySettingsAPI(t *testing.T) {
	t.Parallel()
	_, store := datastore.MustNewTestStore(t, true, false)
	files, err := filesystem.NewService(t.TempDir(), "")
	require.NoError(t, err)
	h := NewHandler(testhelpers.NewTestRequestBouncer())
	h.DataStore, h.FileService = store, files

	call := func(method, body string, want int) *portainer.RuntimeResourcePolicy {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/settings", strings.NewReader(body)))
		require.Equal(t, want, w.Code, w.Body.String())
		if want != http.StatusOK {
			return nil
		}
		var result portainer.Settings
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.NotNil(t, result.RuntimeResourcePolicy)
		return result.RuntimeResourcePolicy
	}
	defaults := portainer.DefaultRuntimeResourcePolicy()
	require.Equal(t, defaults, *call(http.MethodGet, "", http.StatusOK))
	policy := portainer.RuntimeResourcePolicy{
		Enabled: true, CPUPercent: 15, MemoryPercent: 5, HostCPUPercent: 70, HostMemoryPercent: 60,
		DiskLimitMiB: 256, HostDiskMiB: 4096, LogSizeMiB: 10,
	}
	payload, err := json.Marshal(settingsUpdatePayload{RuntimeResourcePolicy: &policy})
	require.NoError(t, err)
	require.Equal(t, policy, *call(http.MethodPut, string(payload), http.StatusOK))
	require.Equal(t, policy, *call(http.MethodPut, `{"LogoURL":""}`, http.StatusOK))
	call(http.MethodPut, `{"RuntimeResourcePolicy":{"Enabled":true}}`, http.StatusBadRequest)
	call(http.MethodPut, `{"RuntimeResourcePolicy":{"CPUPercent":2.5}}`, http.StatusBadRequest)
	require.Equal(t, policy, *call(http.MethodGet, "", http.StatusOK))
	require.Equal(t, defaults, *call(http.MethodPut, `{"RuntimeResourcePolicy":{"Enabled":false}}`, http.StatusOK))
	require.Equal(t, defaults, *call(http.MethodGet, "", http.StatusOK))
}
