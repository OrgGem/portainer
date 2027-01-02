package settings

import (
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
