package security

import (
	"net/http"
	"net/http/httptest"
	"testing"

	portainer "github.com/portainer/portainer/api"

	"github.com/stretchr/testify/require"
)

// Resource names are chosen by users and must not decide which feature is checked.
func TestDockerFeaturesIgnoreResourceNames(t *testing.T) {
	t.Parallel()

	view := func(kind string) []string { return []string{kind + ".view"} }
	manage := func(kind string) []string { return []string{kind + ".view", kind + ".manage"} }
	with := func(feature string) []string { return []string{"containers.view", feature} }

	for _, tc := range []struct {
		method, path string
		want         []string
	}{
		{"DELETE", "/containers/exporter", manage("containers")},
		{"DELETE", "/containers/exec-renamed", manage("containers")},
		{"DELETE", "/containers/archive", manage("containers")},
		{"DELETE", "/containers/parent/exec", manage("containers")},
		{"GET", "/containers/attachments/json", view("containers")},
		{"POST", "/containers/resize-worker/restart", with("containers.operate")},
		{"DELETE", "/volumes/archive-data", manage("volumes")},
		{"DELETE", "/volumes/exec-data", manage("volumes")},
		{"GET", "/volumes/attachments", view("volumes")},
		{"GET", "/volumes/get", view("volumes")},
		{"DELETE", "/networks/export-net", manage("networks")},
		{"DELETE", "/images/export", manage("images")},
		{"GET", "/images/library/exec/json", view("images")},

		{"POST", "/containers/app/exec", with("containers.console")},
		{"POST", "/containers/app/attach", with("containers.console")},
		{"GET", "/containers/app/attach/ws", with("containers.console")},
		{"POST", "/containers/app/resize", with("containers.console")},
		{"POST", "/exec/abc/start", with("containers.console")},
		{"GET", "/exec/abc/json", with("containers.console")},
		{"GET", "/containers/app/archive", with("containers.files")},
		{"HEAD", "/containers/app/archive", with("containers.files")},
		{"PUT", "/containers/app/archive", with("containers.files")},
		{"GET", "/containers/app/export", with("containers.files")},
		{"GET", "/images/get", manage("images")},
		{"GET", "/images/library/nginx/get", manage("images")},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequest(tc.method, "/api/endpoints/1/docker/v1.47"+tc.path, nil)
			require.Equal(t, tc.want, StandaloneRequestFeatures(r, false))
		})
	}
}

func TestDockerRoleAllowlistIgnoresResourceNames(t *testing.T) {
	t.Parallel()

	allowed := func(role portainer.StandaloneRole, path string) bool {
		return StandaloneRoleAllowsRequest(role, httptest.NewRequest(http.MethodGet, "/api/endpoints/1/docker"+path, nil), false)
	}

	require.True(t, allowed(portainer.StandaloneHelpdesk, "/volumes/attachments"))
	require.True(t, allowed(portainer.StandaloneEnvironmentAdmin, "/networks/attach-net"))
	require.False(t, allowed(portainer.StandaloneHelpdesk, "/containers/app/attach/ws"))
	require.True(t, allowed(portainer.StandaloneOperator, "/containers/app/attach/ws"))
	require.False(t, allowed(portainer.StandaloneOperator, "/containers/app/attach"))
}
