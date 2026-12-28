package stacks

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/system"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/pkg/authorization"
	"github.com/stretchr/testify/require"
)

func TestDeploymentModeRoutes(t *testing.T) {
	h, db, s, sid, ep := setupGitStackUpdateTest(t, &mockStackGitService{})
	host, _ := mockDeploymentAgent(t, h, ep)
	require.NoError(t, db.Snapshot().Create(&portainer.Snapshot{EndpointID: ep.ID, Docker: &portainer.DockerSnapshot{SnapshotRaw: portainer.DockerSnapshotRaw{Info: system.Info{ID: "host1", OSType: "linux"}}}}))
	bot := &portainer.User{Role: portainer.StandardUserRole, Username: "deployer"}
	require.NoError(t, db.User().Create(bot))
	require.NoError(t, db.TeamMembership().Create(&portainer.TeamMembership{TeamID: 4, UserID: bot.ID, Role: portainer.TeamMember}))
	src, err := db.Source().Read(source.InsecureNewAdminContext(), sid)
	require.NoError(t, err)
	src.Public, src.AdministratorsOnly, src.Interval = true, false, "5m"
	require.NoError(t, db.Source().Update(source.InsecureNewAdminContext(), sid, src))
	role := portainer.AccessRole{ID: 3, Name: "Deploy", Enabled: true, Scope: "selected", Resources: []portainer.AccessResource{security.StackTarget(s)}, Permissions: strings.Fields("environment.view stacks.view stacks.deploy git.view git.deploy")}
	d := &portainer.AccessDomain{ID: ep.ID, Endpoints: []portainer.EndpointID{ep.ID}, DaemonID: "host1", Mode: "enforced", Assignments: map[portainer.TeamID]int{4: 3}, Roles: []portainer.AccessRole{role}}
	require.NoError(t, db.UpdateTx(func(tx dataservices.DataStoreTx) error {
		return authorization.SaveAccessState(tx, &portainer.AccessState{Revision: 1, Domains: map[portainer.EndpointID]*portainer.AccessDomain{ep.ID: d}})
	}))
	send := func(body string, admin bool) *httptest.ResponseRecorder {
		method, path := http.MethodPost, "review"
		if body == "" {
			method, path = http.MethodGet, "deployments"
		}
		r := httptest.NewRequest(method, fmt.Sprintf("/stacks/%d/git/%s", s.ID, path), strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		u := &portainer.User{ID: 1, Username: "admin", Role: portainer.AdministratorRole}
		r = r.WithContext(security.StoreRestrictedRequestContext(r, &security.RestrictedRequestContext{UserID: u.ID, User: u, IsAdmin: admin}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	page := func() gitDeploymentPage {
		t.Helper()
		w := send("", true)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "stored-valid-pat")
		require.NotContains(t, w.Body.String(), s.AutoUpdate.Webhook)
		require.NotContains(t, w.Body.String(), "Binding")
		var result gitDeploymentPage
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		return result
	}
	p := page()
	require.True(t, p.LegacyMode)
	require.Equal(t, runs.Automatic, p.Mode)
	require.True(t, p.AutomationRestricted)
	require.True(t, p.WebhookEnabled)
	require.Equal(t, "5m", p.PollingInterval)
	require.Len(t, p.IdentityOptions, 1)
	body := func(mode string, revision int, id portainer.UserID) string {
		return fmt.Sprintf(`{"Action":"settings","Mode":%q,"Revision":%d,"IdentityID":%d,"Policy":{}}`, mode, revision, id)
	}
	set := func(mode string, revision int, id portainer.UserID) {
		t.Helper()
		w := send(body(mode, revision, id), true)
		require.Less(t, w.Code, 300, w.Body.String())
	}
	require.Equal(t, 403, send(body("automatic", 0, bot.ID), false).Code)
	require.Equal(t, 400, send(body("scheduled", 0, 0), true).Code)
	require.Equal(t, 400, send(body("manual", 0, bot.ID), true).Code)
	require.Equal(t, 400, send(body("automatic", 0, 0), true).Code)
	require.Equal(t, 403, send(body("automatic", 0, 1), true).Code)
	require.Equal(t, 400, send(`{"Action":"settings","Mode":"approval","Enabled":false,"Revision":0}`, true).Code)
	host.Store(`{"ID":"different","Swarm":{"LocalNodeState":"inactive"}}`)
	require.Equal(t, 409, send(body("automatic", 0, bot.ID), true).Code)
	host.Store(`{"ID":"host1","Swarm":{"LocalNodeState":"inactive"}}`)
	set("approval", 0, 0)
	require.True(t, page().ApprovalRequired)
	require.NoError(t, runs.Update(db, s, func(j *runs.Journal) error { j.Pending = &runs.Candidate{ID: "old"}; return nil }))
	set("automatic", 1, bot.ID)
	p = page()
	require.False(t, p.LegacyMode)
	require.False(t, p.ApprovalRequired)
	require.True(t, p.IdentityValid)
	require.Equal(t, bot.ID, p.IdentityID)
	require.Equal(t, bot.Username, p.IdentityName)
	require.Equal(t, 2, p.Revision)
	j, err := runs.Read(db, s)
	require.NoError(t, err)
	require.Nil(t, j.Pending)
	require.Equal(t, 409, send(body("manual", 1, 0), true).Code)
	require.Equal(t, 409, send(`{"Action":"settings","Enabled":false}`, true).Code)
	require.NoError(t, db.User().Delete(bot.ID))
	require.False(t, page().IdentityValid)
	set("manual", 2, 0)
	live, err := db.Stack().Read(s.ID)
	require.NoError(t, err)
	require.Nil(t, live.DeploymentIdentity)
	require.Equal(t, runs.Manual, live.DeploymentMode)
	require.Equal(t, s.AutoUpdate.Webhook, live.AutoUpdate.Webhook)
	require.Equal(t, "5m", page().PollingInterval)
}
