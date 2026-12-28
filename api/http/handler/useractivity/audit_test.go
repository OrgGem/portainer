package useractivity

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/apikey"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/authlog"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/jwt"
	"github.com/stretchr/testify/require"
)

func TestAdvancedAuditLifecycle(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	svc, err := jwt.NewService("1h", store)
	require.NoError(t, err)
	b := security.NewRequestBouncer(t.Context(), store, svc, apikey.NewAPIKeyService(store.APIKeyRepository(), store.User()))
	token := func(name string, role portainer.UserRole) string {
		u := &portainer.User{Username: name, Role: role}
		require.NoError(t, store.User().Create(u))
		jwt, _, err := svc.GenerateToken(&portainer.TokenData{ID: u.ID, Username: name, Role: role})
		require.NoError(t, err)
		return jwt
	}
	admin := token("admin", portainer.AdministratorRole)
	other := token("environment-operator", portainer.StandardUserRole)
	dir := t.TempDir()
	h, stop := Start(t.Context(), dir, b, store)
	defer func() { stop() }()
	request := func(method, path, auth string, payload any, code int, dst any) string {
		t.Helper()
		buf, err := json.Marshal(payload)
		require.NoError(t, err)
		req := httptest.NewRequest(method, "/useractivity/audit/"+path, bytes.NewReader(buf))
		req.Header.Set("Authorization", "Bearer "+auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		require.Equal(t, code, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		if dst != nil {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), dst))
		}
		return w.Body.String()
	}
	for _, path := range []string{"settings", "events", "events.csv", "events/1", "status", "jobs/x"} {
		request("GET", path, other, nil, 403, nil)
	}
	for _, path := range []string{"retention/preview", "vector/test", "vector/replay", "vector/replay/preview", "jobs/x/cancel"} {
		request("POST", path, other, nil, 403, nil)
	}
	request("PUT", "settings", other, nil, 403, nil)
	var c audit.Settings
	request("GET", "settings", admin, nil, 200, &c)
	require.False(t, c.Enabled)
	require.Equal(t, 30, c.AuthenticationDays)
	c.Enabled = true
	c.AuthenticationDays = 90
	old := c
	request("PUT", "settings", admin, c, 200, &c)
	request("PUT", "settings", admin, old, 409, nil)
	require.True(t, audit.Enabled())
	audit.Record(audit.Event{Action: "container.stop", Category: "container", Actor: audit.Actor{Type: "user", Name: "=formula"}, EnvironmentID: 99, TargetName: "test-action", Changes: map[string]audit.Change{"apiKey": {After: "private-value"}}})
	var result audit.Page
	require.Eventually(t, func() bool {
		request("GET", "events?limit=1", admin, nil, 200, &result)
		return len(result.Items) == 1 && result.Items[0].Action == "container.stop"
	}, 8*time.Second, 100*time.Millisecond)
	require.NotEmpty(t, result.NextCursor)
	request("GET", "events?limit=1&cursor="+url.QueryEscape(result.NextCursor)+"&snapshot="+result.Snapshot, admin, nil, 200, nil)
	request("GET", "events?environmentId=2&snapshot="+result.Snapshot, admin, nil, 409, nil)
	request("GET", "events?limit=200", admin, nil, 400, nil)
	request("GET", "events?from=1&to=10000000", admin, nil, 400, nil)
	row := request("GET", "events/"+result.Items[0].ID, admin, nil, 200, nil)
	require.NotContains(t, row, "private-value")
	csv := request("GET", "events.csv?environmentId=99", admin, nil, 200, nil)
	require.Contains(t, csv, "'=formula")
	require.NotContains(t, csv, "private-value")
	require.NoError(t, h.AuthLogs.Append(authlog.Event{Timestamp: time.Now().AddDate(0, 0, -50).Unix(), Type: authlog.Success, StatusCode: 200, Username: "older"}))
	stop()
	h, stop = Start(t.Context(), dir, b, store)
	request("GET", "settings", admin, nil, 200, &c)
	require.Equal(t, 90, c.AuthenticationDays)
	rows, _, err := h.AuthLogs.Read(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	request("GET", "events/"+result.Items[0].ID, admin, nil, 200, nil)
	c.AuthenticationDays = 7
	request("PUT", "settings", admin, c, 409, nil)
	var preview audit.Preview
	request("POST", "retention/preview", admin, c, 200, &preview)
	require.Equal(t, 1, preview.Files)
	require.NotEmpty(t, preview.Token)
	req := updatePayload{Settings: c, PreviewToken: preview.Token}
	req.QuotaMiB++
	request("PUT", "settings", admin, req, 409, nil)
	req.Settings = c
	request("PUT", "settings", admin, req, 200, &c)
	rows, _, err = h.AuthLogs.Read(t.Context())
	require.NoError(t, err)
	require.Empty(t, rows)
	request("POST", "vector/test", admin, audit.Destination{URL: "http://invalid"}, 400, nil)
	request("POST", "vector/replay", admin, replayRequest{ID: "fake", From: 1, To: 60, Token: "fake"}, 409, nil)
}

func TestUnreadablePolicyPreservesAuthenticationHistory(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, false)
	svc, err := jwt.NewService("1h", store)
	require.NoError(t, err)
	b := security.NewRequestBouncer(t.Context(), store, svc, apikey.NewAPIKeyService(store.APIKeyRepository(), store.User()))
	dir := t.TempDir()
	auth := authlog.NewStore(dir)
	day := time.Now().UTC().AddDate(0, 0, -80)
	require.NoError(t, auth.Append(authlog.Event{Timestamp: day.Unix(), Type: authlog.Success, StatusCode: 200}))
	db := store.Connection()
	require.NoError(t, db.SetServiceName(policyBucket))
	require.NoError(t, db.UpdateObject(policyBucket, policyKey, map[string]int{"authenticationDays": -1}))
	_, stop := Start(t.Context(), dir, b, store)
	defer stop()
	require.FileExists(t, filepath.Join(dir, "logs", "authentication", day.Format("2006-01-02")+".jsonl"))
}
