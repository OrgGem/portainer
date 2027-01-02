package settings

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/internal/testhelpers"

	"github.com/stretchr/testify/require"
)

func TestRemoteBrowserImageSetting(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, true)
	files, err := filesystem.NewService(t.TempDir(), "")
	require.NoError(t, err)
	h := NewHandler(testhelpers.NewTestRequestBouncer())
	h.DataStore, h.FileService = store, files

	put := func(body string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/settings", strings.NewReader(body)))
		return w.Code
	}
	image := func() string {
		s, err := store.Settings().Settings()
		require.NoError(t, err)
		return s.RemoteBrowserImage
	}

	pinned := "jlesage/firefox-esr@sha256:" + strings.Repeat("a", 64)
	for _, value := range []string{pinned, "registry.example:5000/team/firefox:v1", "sha256:" + strings.Repeat("b", 64)} {
		require.Equal(t, http.StatusOK, put(`{"RemoteBrowserImage":"  `+value+` "}`), value)
		require.Equal(t, value, image())
	}

	for _, value := range []string{"Upper/Case", "a b", "firefox;id", "http://example/firefox", strings.Repeat("a", 600)} {
		require.Equal(t, http.StatusBadRequest, put(`{"RemoteBrowserImage":"`+value+`"}`), value)
	}

	// An update of something else keeps the image, an empty value clears it.
	last := image()
	require.Equal(t, http.StatusOK, put(`{"TemplatesURL":""}`))
	require.Equal(t, last, image())
	require.Equal(t, http.StatusOK, put(`{"RemoteBrowserImage":""}`))
	require.Empty(t, image())
}

// Which image runs in sessions is security relevant, so a change is audited.
func TestRemoteBrowserImageAudit(t *testing.T) {
	event := &audit.Event{}
	policies(&portainer.Settings{}).compare(event, policies(&portainer.Settings{RemoteBrowserImage: "jlesage/firefox-esr"}))
	require.Equal(t, audit.Change{After: "jlesage/firefox-esr"}, event.Changes["remoteBrowserImage"])
}

func TestRemoteBrowserWorkerSetting(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	files, err := filesystem.NewService(t.TempDir(), "")
	require.NoError(t, err)
	h := NewHandler(testhelpers.NewTestRequestBouncer())
	h.DataStore, h.FileService = store, files

	call := func(method, body string, status int) portainer.Settings {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/settings", strings.NewReader(body)))
		require.Equal(t, status, w.Code, w.Body.String())
		var settings portainer.Settings
		if status == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &settings))
			require.NotNil(t, settings.RemoteBrowserWorker)
		}
		return settings
	}

	// Return effective defaults without migrating the store on read or image updates.
	defaults := portainer.DefaultBrowserWorkerSettings()
	require.Equal(t, &defaults, call(http.MethodGet, "", http.StatusOK).RemoteBrowserWorker)
	require.Equal(t, &defaults, call(http.MethodPut, `{"RemoteBrowserImage":"jlesage/firefox-esr"}`, http.StatusOK).RemoteBrowserWorker)
	stored, err := store.Settings().Settings()
	require.NoError(t, err)
	require.Nil(t, stored.RemoteBrowserWorker)

	const worker = `{"CPUMilli":1250,"MemoryMiB":1024,"PidsLimit":256,"SessionTimeoutMinutes":5,"Resolution":"1600x900","FrameRate":20}`
	want := portainer.BrowserWorkerSettings{
		CPUMilli: 1250, MemoryMiB: 1024, PidsLimit: 256,
		SessionTimeoutMinutes: 5, Resolution: "1600x900", FrameRate: 20,
	}
	saved := call(http.MethodPut, `{"RemoteBrowserWorker":`+worker+`}`, http.StatusOK)
	require.Equal(t, &want, saved.RemoteBrowserWorker)
	require.Equal(t, "jlesage/firefox-esr", saved.RemoteBrowserImage)
	require.Equal(t, &want, call(http.MethodPut, `{"LogoURL":""}`, http.StatusOK).RemoteBrowserWorker)

	// The entire update must fail if the policy is incomplete or invalid.
	for _, invalid := range []string{
		`{}`, `{"CPUMilli":500}`,
		strings.Replace(worker, "1250", "250.5", 1),
		strings.Replace(worker, "1024", "0", 1),
		strings.Replace(worker, "1600x900", "unexpected", 1),
	} {
		call(http.MethodPut, `{"RemoteBrowserImage":"","RemoteBrowserWorker":`+invalid+`}`, http.StatusBadRequest)
	}
	got := call(http.MethodGet, "", http.StatusOK)
	require.Equal(t, &want, got.RemoteBrowserWorker)
	require.Equal(t, "jlesage/firefox-esr", got.RemoteBrowserImage)
}

func TestRemoteBrowserWorkerAudit(t *testing.T) {
	event := &audit.Event{}
	before := policies(&portainer.Settings{})
	worker := portainer.DefaultBrowserWorkerSettings()
	settings := &portainer.Settings{RemoteBrowserWorker: &worker}
	before.compare(event, policies(settings))
	require.Empty(t, event.Changes)

	worker.CPUMilli = 1000
	worker.Resolution = "1600x900"
	before.compare(event, policies(settings))
	require.Equal(t, map[string]audit.Change{
		"browserCPUMilli":   {Before: "500", After: "1000"},
		"browserResolution": {Before: "1280x720", After: "1600x900"},
	}, event.Changes)
}
