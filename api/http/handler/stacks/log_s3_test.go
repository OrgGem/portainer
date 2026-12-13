package stacks

import (
	"net/http/httptest"
	"testing"

	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func TestLogS3BindingAndIsolation(t *testing.T) {
	h, _, _, _ := managedFixture(t)
	first := logexport.S3Target{EnvironmentID: 1, Name: "Archive", Bucket: "local-archive", Region: "us-east-1", Prefix: "prod"}
	other := logexport.S3Target{EnvironmentID: 2, Name: "Other", Bucket: "other-archive", Region: "us-east-1", Prefix: "test"}
	h.exports = &logRuntime{catalog: []logexport.S3Target{first, other}}
	call := func(method, path string, admin bool, body any, status int) []byte {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(method, "/stacks/log-mappings"+path+"?environmentId=1", string(b), admin))
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.Bytes()
	}
	for _, method := range []string{"GET", "POST"} {
		call(method, "/s3", false, nil, 403)
	}
	view := call("GET", "/s3", true, nil, 200)
	require.Contains(t, string(view), first.Bucket)
	require.NotContains(t, string(view), other.Bucket)
	call("POST", "/s3", true, nil, 400)
	// S3-only deployments have no Host storage.
	call("GET", "/retention", true, nil, 200)
	var c logexport.Config
	require.NoError(t, json.Unmarshal(call("PUT", "", true, logexport.Change{Action: "destination", Kind: "S3", Name: "logs"}, 200), &c))
	dest := c.Destinations[0].ID
	change := logexport.Change{Action: "bind-s3", ID: dest, Version: c.Version, Binding: other.Fingerprint()}
	call("PUT", "", true, change, 400)
	change.Binding = first.Fingerprint()
	call("PUT", "", false, change, 403)
	call("PUT", "", true, map[string]any{"Action": "bind-s3", "Bucket": "client-choice", "ID": dest, "Binding": change.Binding}, 400)
	bound := call("PUT", "", true, change, 200)
	require.NoError(t, json.Unmarshal(bound, &c))
	require.Equal(t, first.Fingerprint(), c.S3Bindings[dest])
	require.NotContains(t, string(bound), first.Bucket)
	call("PUT", "", true, change, 409)
}
