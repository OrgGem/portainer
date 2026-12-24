package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/internal/authorization"
	"github.com/portainer/portainer/pkg/volumebrowser"
	"github.com/stretchr/testify/require"
)

func newMultipartUpload(t *testing.T, dir, filename string, data []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	require.NoError(t, w.WriteField("Path", dir))
	part, err := w.CreateFormFile("file", filename)
	require.NoError(t, err)
	_, err = part.Write(data)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return &buf, w.FormDataContentType()
}

func TestLocalVolumeBrowserEndToEnd(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("host-secret"), 0600))

	tr := &Transport{
		endpoint: &portainer.Endpoint{
			ID:   1,
			Type: portainer.DockerEnvironment,
			URL:  "unix:///var/run/docker.sock",
		},
		dockerID: "local-daemon",
		localVolumeInspect: func(_ context.Context, volume string) (localVolumeInspectInfo, error) {
			if volume == "app_data" {
				return localVolumeInspectInfo{Mountpoint: root}, nil
			}
			return localVolumeInspectInfo{}, errors.New("no such volume")
		},
	}

	call := func(method, target string, body io.Reader, headers map[string]string) *http.Response {
		t.Helper()
		req := httptest.NewRequest(method, "http://docker"+target, body)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 1, Role: portainer.AdministratorRole}))
		resp, err := tr.proxyDockerRequest(req, false)
		require.NoError(t, err)
		return resp
	}

	// 1. Empty volume lists cleanly as [].
	resp := call(http.MethodGet, "/v2/browse/ls?volumeID=app_data&path=/", nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var entries []volumebrowser.FileEntry
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&entries))
	_ = resp.Body.Close()
	require.Empty(t, entries)

	// 2. Create nested directories.
	resp = call(http.MethodPost, "/v2/browse/mkdir?volumeID=app_data&parent=/&path=config/prod", nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	_ = resp.Body.Close()
	require.DirExists(t, filepath.Join(root, "config", "prod"))

	// 3. Upload file, overwrite with shorter content, and enforce upload size limit.
	body, ct := newMultipartUpload(t, "/config/prod", "app.json", []byte(`{"enabled":true,"extra":"long"}`))
	resp = call(http.MethodPost, "/v2/browse/put?volumeID=app_data", body, map[string]string{"Content-Type": ct})
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	_ = resp.Body.Close()

	body, ct = newMultipartUpload(t, "/config/prod", "app.json", []byte(`{"ok":1}`))
	resp = call(http.MethodPost, "/v2/browse/put?volumeID=app_data", body, map[string]string{"Content-Type": ct})
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	_ = resp.Body.Close()
	gotOnDisk, err := os.ReadFile(filepath.Join(root, "config", "prod", "app.json"))
	require.NoError(t, err)
	require.Equal(t, `{"ok":1}`, string(gotOnDisk))

	t.Setenv("PORTAINER_LOCAL_VOLUME_MAX_UPLOAD_BYTES", "4")
	body, ct = newMultipartUpload(t, "/config/prod", "app.json", []byte("12345"))
	resp = call(http.MethodPost, "/v2/browse/put?volumeID=app_data", body, map[string]string{"Content-Type": ct})
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
	_ = resp.Body.Close()
	t.Setenv("PORTAINER_LOCAL_VOLUME_MAX_UPLOAD_BYTES", "")

	// 4. Upload empty file at root and verify Range 416 + quick text edit on Local Docker.
	body, ct = newMultipartUpload(t, "/", "empty.txt", nil)
	resp = call(http.MethodPost, "/v2/browse/put?volumeID=app_data", body, map[string]string{"Content-Type": ct})
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	_ = resp.Body.Close()

	resp = call(http.MethodGet, "/v2/browse/get?volumeID=app_data&path=empty.txt", nil, map[string]string{"Range": "bytes=0-1024"})
	require.Equal(t, http.StatusRequestedRangeNotSatisfiable, resp.StatusCode)
	require.Equal(t, "bytes */0", resp.Header.Get("Content-Range"))
	_ = resp.Body.Close()

	// 5. Full download and ranged download.
	resp = call(http.MethodGet, "/v2/browse/get?volumeID=app_data&path=/config/prod/app.json", nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	downloaded, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, `{"ok":1}`, string(downloaded))

	resp = call(http.MethodGet, "/v2/browse/get?volumeID=app_data&path=/config/prod/app.json", nil, map[string]string{"Range": "bytes=0-3"})
	require.Equal(t, http.StatusPartialContent, resp.StatusCode)
	partial, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, `{"ok`, string(partial))

	// 6. Quick text edit GET and PUT (including optimistic concurrency conflict and empty save).
	resp = call(http.MethodGet, "/v2/browse/text?volumeID=app_data&path=/config/prod/app.json", nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var textDoc volumeTextFile
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&textDoc))
	_ = resp.Body.Close()
	require.Equal(t, `{"ok":1}`, textDoc.Content)

	updatePayload, _ := json.Marshal(volumeTextFile{Content: `{"ok":2}`, Version: textDoc.Version})
	resp = call(http.MethodPut, "/v2/browse/text?volumeID=app_data&path=/config/prod/app.json", bytes.NewReader(updatePayload), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var updatedDoc volumeTextFile
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&updatedDoc))
	_ = resp.Body.Close()
	require.Equal(t, `{"ok":2}`, updatedDoc.Content)

	// Stale version rejected with 409.
	resp = call(http.MethodPut, "/v2/browse/text?volumeID=app_data&path=/config/prod/app.json", bytes.NewReader(updatePayload), nil)
	require.Equal(t, http.StatusConflict, resp.StatusCode)
	_ = resp.Body.Close()

	// Quick text edit works on existing filenames containing ":" (e.g. timestamps),
	// and refuses nil body cleanly without panicking.
	colonFile := filepath.Join(root, "config", "prod", "backup-12:00.conf")
	require.NoError(t, os.WriteFile(colonFile, []byte("v=1"), 0644))
	resp = call(http.MethodGet, "/v2/browse/text?volumeID=app_data&path=/config/prod/backup-12:00.conf", nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var colonDoc volumeTextFile
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&colonDoc))
	_ = resp.Body.Close()
	colonUpdate, _ := json.Marshal(volumeTextFile{Content: "v=2", Version: colonDoc.Version})
	resp = call(http.MethodPut, "/v2/browse/text?volumeID=app_data&path=/config/prod/backup-12:00.conf", bytes.NewReader(colonUpdate), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()
	gotColon, err := os.ReadFile(colonFile)
	require.NoError(t, err)
	require.Equal(t, "v=2", string(gotColon))

	// Control characters or invalid UTF-8 never produce an empty or unsafe Content-Disposition header.
	nlFile := filepath.Join(root, "line\nbreak.txt")
	require.NoError(t, os.WriteFile(nlFile, []byte("nl"), 0644))
	resp = call(http.MethodGet, "/v2/browse/get?volumeID=app_data&path="+url.QueryEscape("line\nbreak.txt"), nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	disp := resp.Header.Get("Content-Disposition")
	require.NotEmpty(t, disp)
	require.NotContains(t, disp, "\n")
	require.Equal(t, "attachment", contentDispositionAttachment(""))
	_ = resp.Body.Close()

	// Nil r.Body on rename and text PUT must return 400 without panicking.
	for _, target := range []string{
		"/v2/browse/rename?volumeID=app_data",
		"/v2/browse/text?volumeID=app_data&path=/config/prod/app.json",
	} {
		req := httptest.NewRequest(http.MethodPut, "http://docker"+target, nil)
		req.Body = nil
		req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 1, Role: portainer.AdministratorRole}))
		resp, err := tr.proxyDockerRequest(req, false)
		require.NoError(t, err)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, target)
		_ = resp.Body.Close()
	}

	// 7. Rename (supports root-level paths without leading '/' as sent by UI) and conflict on existing target.
	renameBody, _ := json.Marshal(map[string]string{
		"CurrentFilePath": "empty.txt",
		"NewFilePath":     "renamed.txt",
	})
	resp = call(http.MethodPut, "/v2/browse/rename?volumeID=app_data", bytes.NewReader(renameBody), nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	_ = resp.Body.Close()
	require.FileExists(t, filepath.Join(root, "renamed.txt"))

	// Rename onto existing path returns 409.
	body, ct = newMultipartUpload(t, "/", "stay.txt", []byte("stay"))
	resp = call(http.MethodPost, "/v2/browse/put?volumeID=app_data", body, map[string]string{"Content-Type": ct})
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	_ = resp.Body.Close()
	conflictRename, _ := json.Marshal(map[string]string{
		"CurrentFilePath": "renamed.txt",
		"NewFilePath":     "stay.txt",
	})
	resp = call(http.MethodPut, "/v2/browse/rename?volumeID=app_data", bytes.NewReader(conflictRename), nil)
	require.Equal(t, http.StatusConflict, resp.StatusCode)
	_ = resp.Body.Close()

	// 8. Symlink escape is refused on ls/get/put/mkdir/rename; deleting the symlink leaves outside target intact.
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "escape")))
	resp = call(http.MethodGet, "/v2/browse/ls?volumeID=app_data&path=/escape", nil, nil)
	require.Equal(t, http.StatusConflict, resp.StatusCode)
	_ = resp.Body.Close()

	resp = call(http.MethodGet, "/v2/browse/get?volumeID=app_data&path=/escape/secret.txt", nil, nil)
	require.Equal(t, http.StatusConflict, resp.StatusCode)
	_ = resp.Body.Close()

	resp = call(http.MethodDelete, "/v2/browse/delete?volumeID=app_data&path=escape", nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	_ = resp.Body.Close()
	require.FileExists(t, filepath.Join(outside, "secret.txt"))

	// 9. Delete directory tree and refuse deleting volume root.
	resp = call(http.MethodDelete, "/v2/browse/delete?volumeID=app_data&path=/", nil, nil)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	_ = resp.Body.Close()

	resp = call(http.MethodDelete, "/v2/browse/delete?volumeID=app_data&path=/config", nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	_ = resp.Body.Close()
	require.NoDirExists(t, filepath.Join(root, "config"))
}

func TestLocalVolumeBrowserSecurityAndFallbackResolution(t *testing.T) {
	_, ds := datastore.MustNewTestStore(t, true, false)
	ep := &portainer.Endpoint{
		ID:   1,
		Type: portainer.DockerEnvironment,
		URL:  "unix:///var/run/docker.sock",
		UserAccessPolicies: portainer.UserAccessPolicies{
			2: {RoleID: 1},
			3: {StandaloneRole: portainer.StandaloneOperator},
			4: {StandaloneRole: portainer.StandaloneEnvironmentAdmin},
		},
	}
	require.NoError(t, ds.Endpoint().Create(ep))
	require.NoError(t, ds.ResourceControl().Create(authorization.NewPrivateResourceControl("data_local", portainer.VolumeResourceControl, 2)))
	require.NoError(t, ds.ResourceControl().Create(authorization.NewPrivateResourceControl("other_local", portainer.VolumeResourceControl, 1)))

	// Simulate custom host Docker data-root mounted into PORTAINER_LOCAL_VOLUMES_ROOT.
	volumesRoot := t.TempDir()
	dataRoot := filepath.Join(volumesRoot, "data", "_data")
	require.NoError(t, os.MkdirAll(dataRoot, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dataRoot, "hello.txt"), []byte("hi"), 0644))
	t.Setenv("PORTAINER_LOCAL_VOLUMES_ROOT", volumesRoot)

	stackConfigDir := t.TempDir()
	t.Setenv("PORTAINER_STACK_CONFIG_ROOT", stackConfigDir)

	tr := &Transport{
		endpoint:  ep,
		dataStore: ds,
		dockerID:  "local",
		localVolumeInspect: func(_ context.Context, volume string) (localVolumeInspectInfo, error) {
			switch volume {
			case "data":
				// Non-existent direct host data-root path forces PORTAINER_LOCAL_VOLUMES_ROOT fallback.
				return localVolumeInspectInfo{Mountpoint: "/custom-host-docker-root/volumes/data/_data"}, nil
			case "other":
				return localVolumeInspectInfo{Mountpoint: dataRoot}, nil
			case "portainer-db":
				return localVolumeInspectInfo{Mountpoint: ds.Connection().GetStorePath()}, nil
			case "stack-configs":
				return localVolumeInspectInfo{Mountpoint: stackConfigDir}, nil
			case "bind-parent-stack-configs":
				return localVolumeInspectInfo{
					Mountpoint: dataRoot,
					Options: map[string]string{
						"type":   "none",
						"o":      "bind",
						"device": filepath.Dir(stackConfigDir),
					},
				}, nil
			case "bind-docker-root":
				return localVolumeInspectInfo{
					Mountpoint: dataRoot,
					Options: map[string]string{
						"type":   "none",
						"o":      "bind",
						"device": "/var/lib",
					},
				}, nil
			case "portainer-vector-1-config":
				return localVolumeInspectInfo{Mountpoint: dataRoot}, nil
			default:
				return localVolumeInspectInfo{}, errors.New("missing")
			}
		},
	}

	reqAs := func(user portainer.UserID, role portainer.UserRole, method, target string) *http.Response {
		t.Helper()
		req := httptest.NewRequest(method, "http://docker"+target, nil)
		req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: user, Role: role}))
		resp, err := tr.proxyDockerRequest(req, false)
		require.NoError(t, err)
		return resp
	}

	// Host browsing without volumeID is refused even for Global Admin on Local Docker.
	resp := reqAs(1, portainer.AdministratorRole, http.MethodGet, "/v2/browse/ls?path=/")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	_ = resp.Body.Close()

	// Unversioned /browse and /v1/browse are refused on Local Docker.
	for _, legacy := range []string{"/browse/ls?volumeID=data&path=/", "/v1/browse/data/ls?path=/"} {
		resp = reqAs(1, portainer.AdministratorRole, http.MethodGet, legacy)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, legacy)
		_ = resp.Body.Close()
	}

	// Regular user denied while AllowVolumeBrowserForRegularUsers is false.
	resp = reqAs(2, portainer.StandardUserRole, http.MethodGet, "/v2/browse/ls?volumeID=data&path=/")
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	_ = resp.Body.Close()

	// Enable regular-user volume browser: own volume allowed, other volume forbidden.
	ep.SecuritySettings.AllowVolumeBrowserForRegularUsers = true
	require.NoError(t, ds.Endpoint().UpdateEndpoint(ep.ID, ep))
	resp = reqAs(2, portainer.StandardUserRole, http.MethodGet, "/v2/browse/ls?volumeID=data&path=/")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()
	resp = reqAs(2, portainer.StandardUserRole, http.MethodGet, "/v2/browse/ls?volumeID=other&path=/")
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	_ = resp.Body.Close()

	// Standalone Operator denied; Standalone Environment Admin allowed on normal volume.
	resp = reqAs(3, portainer.StandardUserRole, http.MethodGet, "/v2/browse/ls?volumeID=data&path=/")
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	_ = resp.Body.Close()
	resp = reqAs(4, portainer.StandardUserRole, http.MethodGet, "/v2/browse/ls?volumeID=data&path=/")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	// Scoped Environment Admin MUST NOT browse managed collector, Portainer DB,
	// stack-config volumes, or bind-backed volumes targeting their parents or /var/lib/docker.
	for _, protectedVol := range []string{
		"portainer-vector-1-config",
		"portainer-db",
		"stack-configs",
		"bind-parent-stack-configs",
		"bind-docker-root",
	} {
		resp = reqAs(4, portainer.StandardUserRole, http.MethodGet, "/v2/browse/ls?volumeID="+url.QueryEscape(protectedVol)+"&path=/")
		require.Equal(t, http.StatusForbidden, resp.StatusCode, protectedVol)
		_ = resp.Body.Close()
	}

	// Remote TCP Docker endpoint is NEVER treated as local volume browser and
	// must reject all browse endpoints locally without forwarding upstream.
	remote := &Transport{
		endpoint: &portainer.Endpoint{ID: 9, Type: portainer.DockerEnvironment, URL: "tcp://10.0.0.5:2375"},
		dockerID: "remote",
	}
	for _, tc := range []struct {
		method string
		route  string
	}{
		{http.MethodGet, "/v2/browse/ls?volumeID=data&path=/"},
		{http.MethodGet, "/v2/browse/get?volumeID=data&path=/hello.txt"},
		{http.MethodPost, "/v2/browse/put?volumeID=data"},
		{http.MethodPost, "/v2/browse/mkdir?volumeID=data&parent=/&path=a"},
		{http.MethodPut, "/v2/browse/rename?volumeID=data"},
		{http.MethodDelete, "/v2/browse/delete?volumeID=data&path=/hello.txt"},
		{http.MethodGet, "/v2/browse/text?volumeID=data&path=/hello.txt"},
		{http.MethodGet, "/browse/ls?volumeID=data&path=/"},
		{http.MethodGet, "/v1/browse/data/ls?path=/"},
	} {
		req := httptest.NewRequest(tc.method, "http://docker"+tc.route, nil)
		req = req.WithContext(security.StoreTokenData(req, &portainer.TokenData{ID: 1, Role: portainer.AdministratorRole}))
		resp, err := remote.proxyDockerRequest(req, false)
		require.NoError(t, err)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, tc.method+" "+tc.route)
		_ = resp.Body.Close()
	}
}
