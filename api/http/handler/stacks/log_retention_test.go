package stacks

import (
	"net/http/httptest"
	"os"
	"path"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func TestHostRetentionApprovalAndRevocation(t *testing.T) {
	h, store, _, ep := managedFixture(t)
	admin := &portainer.User{Username: "approver", Role: portainer.AdministratorRole}
	for _, name := range []string{"first", "second"} {
		if _, err := store.User().Read(2); err == nil {
			break
		}
		admin.Username = name
		require.NoError(t, store.User().Create(admin))
	}
	admin, err := store.User().Read(2)
	require.NoError(t, err)
	admin.Role = portainer.AdministratorRole
	require.NoError(t, store.User().Update(2, admin))
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	host, err := logexport.OpenHost(t.Context(), dir, "")
	require.NoError(t, err)
	h.exports = &logRuntime{host: host, wake: make(chan struct{}, 1)}
	_, err = logexport.Update(store, ep.ID, logexport.Change{Action: "destination", Kind: "Host", Name: "archive"}, "", nil, true)
	require.NoError(t, err)
	c, err := logexport.Update(store, ep.ID, logexport.Change{Version: 1, Action: "destination", Kind: "S3", Name: "bucket"}, "", nil, true)
	require.NoError(t, err)
	id := c.Destinations[0].ID
	name := filesystem.JoinPaths(dir, "env-1/host-"+id+"/stack-42/review/api/rule-1e970aba-bb5e-42c2-b4ed-44b3d286990b/v3/2025/01/03/11.csv")
	put := func() {
		require.NoError(t, os.MkdirAll(path.Dir(name), 0700))
		require.NoError(t, os.WriteFile(name, []byte("expired"), 0600))
		old := time.Now().AddDate(0, 0, -31)
		require.NoError(t, os.Chtimes(name, old, old))
	}
	put()
	call := func(method string, userIsAdmin bool, req retentionRequest, status int) []byte {
		body, err := json.Marshal(req)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, operatorRequest(method, "/stacks/log-mappings/retention?environmentId=1", string(body), userIsAdmin))
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.Bytes()
	}
	h.sweepRetention(t.Context(), time.Now())
	require.FileExists(t, name)
	req := retentionRequest{Version: 2, Action: "preview", DestinationID: id, ContinuousDays: 14}
	for _, method := range []string{"GET", "POST", "PUT"} {
		call(method, false, req, 403)
	}
	var preview logexport.RetentionReport
	require.NoError(t, json.Unmarshal(call("POST", true, req, 200), &preview))
	require.Equal(t, 1, preview.Continuous.Files)
	require.Zero(t, preview.Removed.Files)
	require.FileExists(t, name)
	req.Action = "enable"
	call("PUT", true, req, 400)
	req.ConfirmDelete = true
	req.DestinationID = c.Destinations[1].ID
	call("PUT", true, req, 400)
	req.DestinationID = id
	call("PUT", true, req, 204)
	call("PUT", true, req, 409)
	require.FileExists(t, name)
	h.sweepRetention(t.Context(), time.Now())
	require.NoFileExists(t, name)
	var state retentionResponse
	require.NoError(t, json.Unmarshal(call("GET", true, req, 200), &state))
	require.Equal(t, 1, state.Last[id].Removed.Files)
	require.Equal(t, 14, state.Policies[id].ContinuousDays)
	put()
	admin.Role = portainer.StandardUserRole
	require.NoError(t, store.User().Update(2, admin))
	h.sweepRetention(t.Context(), time.Now())
	require.FileExists(t, name)
	admin.Role = portainer.AdministratorRole
	require.NoError(t, store.User().Update(2, admin))
	req.Action = "disable"
	req.Version = 3
	call("PUT", true, req, 204)
	h.sweepRetention(t.Context(), time.Now())
	require.FileExists(t, name)
}

func TestHostRetentionStartupAtQuota(t *testing.T) {
	h, store, _, ep := managedFixture(t)
	admin := &portainer.User{Username: "approver", Role: portainer.AdministratorRole}
	require.NoError(t, store.User().Create(admin))
	config, err := logexport.Update(store, ep.ID, logexport.Change{Action: "destination", Kind: "Host", Name: "archive"}, "", nil, true)
	require.NoError(t, err)
	id := config.Destinations[0].ID
	require.NoError(t, logexport.SaveRetention(store, ep.ID, config.Version, id, &logexport.RetentionPolicy{
		ContinuousDays: 1, UpdatedBy: admin.ID, UpdatedAt: time.Now().Unix(),
	}))

	// Simulate restarting with a full export root and no Vector installed.
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("PORTAINER_LOG_EXPORT_ROOT", dir)
	t.Setenv("PORTAINER_LOG_EXPORT_MAX_MIB", "1")
	t.Setenv("PORTAINER_VECTOR_BINARY", "")
	name := filesystem.JoinPaths(dir, "env-1/host-"+id+"/stack-42/review/api/rule-1e970aba-bb5e-42c2-b4ed-44b3d286990b/v3/2020/01/03/11.tsv")
	require.NoError(t, os.MkdirAll(path.Dir(name), 0700))
	require.NoError(t, os.WriteFile(name, make([]byte, 1<<20), 0600))
	old := time.Now().Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(name, old, old))

	h.StartLogExports(t.Context())
	require.NotNil(t, h.exports)
	require.Eventually(t, func() bool {
		h.retention.mu.Lock()
		defer h.retention.mu.Unlock()
		return h.retention.last[ep.ID][id].Removed.Files == 1
	}, 3*time.Second, 10*time.Millisecond)
	require.NoFileExists(t, name)
	require.EqualValues(t, 1<<20, h.exports.host.RemainingBytes())
}
