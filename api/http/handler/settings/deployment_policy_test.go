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

func TestDeploymentPolicySettingsAPI(t *testing.T) {
	t.Parallel()
	_, store := datastore.MustNewTestStore(t, true, false)
	files, err := filesystem.NewService(t.TempDir(), "")
	require.NoError(t, err)
	h := NewHandler(testhelpers.NewTestRequestBouncer())
	h.DataStore, h.FileService = store, files

	call := func(method, body string, want int) portainer.Settings {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/settings", strings.NewReader(body)))
		require.Equal(t, want, w.Code, w.Body.String())
		var result portainer.Settings
		if want == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			require.NotNil(t, result.DeploymentPolicy)
		}
		return result
	}

	defaults := portainer.DeploymentPolicy{Enabled: false, MaxConcurrentDeployments: 1, CooldownSeconds: 30}
	require.Equal(t, defaults, *call(http.MethodGet, "", http.StatusOK).DeploymentPolicy)
	build := portainer.DefaultComposeBuildPolicy()
	build.MemoryBasis = portainer.ComposeBuildMemoryBasisAvailable
	build.MemoryPercent = 65
	build.MaxConcurrentBuilds = 3
	runtime := portainer.DefaultRuntimeResourcePolicy()
	runtime.Enabled = true
	runtime.CPUPercent = 8
	legacy, err := json.Marshal(settingsUpdatePayload{ComposeBuildPolicy: &build, RuntimeResourcePolicy: &runtime})
	require.NoError(t, err)
	require.Equal(t, defaults, *call(http.MethodPut, string(legacy), http.StatusOK).DeploymentPolicy)

	policy := portainer.DeploymentPolicy{Enabled: true, MaxConcurrentDeployments: 8, CooldownSeconds: 0}
	saved := call(http.MethodPut, `{"DeploymentPolicy":{"Enabled":true,"MaxConcurrentDeployments":8,"CooldownSeconds":0}}`, http.StatusOK)
	require.Equal(t, policy, *saved.DeploymentPolicy)
	require.Equal(t, build, *saved.ComposeBuildPolicy)
	require.Equal(t, runtime, *saved.RuntimeResourcePolicy)
	require.Equal(t, policy, *call(http.MethodPut, string(legacy), http.StatusOK).DeploymentPolicy)
	require.Equal(t, policy, *call(http.MethodPut, `{"LogoURL":""}`, http.StatusOK).DeploymentPolicy)

	for _, invalid := range []string{
		`{"Enabled":true}`,
		`{"Enabled":true,"MaxConcurrentDeployments":0,"CooldownSeconds":30}`,
		`{"Enabled":false,"MaxConcurrentDeployments":9,"CooldownSeconds":30}`,
		`{"Enabled":true,"MaxConcurrentDeployments":1.5,"CooldownSeconds":30}`,
		`{"Enabled":true,"MaxConcurrentDeployments":1,"CooldownSeconds":-1}`,
		`{"Enabled":true,"MaxConcurrentDeployments":1,"CooldownSeconds":3601}`,
		`{"Enabled":true,"MaxConcurrentDeployments":1,"CooldownSeconds":2.5}`,
	} {
		call(http.MethodPut, `{"DeploymentPolicy":`+invalid+`}`, http.StatusBadRequest)
	}
	require.Equal(t, policy, *call(http.MethodGet, "", http.StatusOK).DeploymentPolicy)
	call(http.MethodPut, `{"DeploymentPolicy":{"Enabled":false,"MaxConcurrentDeployments":1,"CooldownSeconds":3600}}`, http.StatusOK)
	require.Equal(t, portainer.DeploymentPolicy{MaxConcurrentDeployments: 1, CooldownSeconds: 3600}, *call(http.MethodGet, "", http.StatusOK).DeploymentPolicy)
}
