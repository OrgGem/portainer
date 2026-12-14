package stacks

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/pkg/libstack"
	"github.com/stretchr/testify/require"
)

func TestReviewedImageMatchesBuildResult(t *testing.T) {
	svc := runs.ServiceChange{Name: "api", After: "app:latest", Build: &libstack.BuildSource{Context: ".", Dockerfile: "Dockerfile"}}
	detail := container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{Image: "sha256:built"}, Config: &container.Config{Image: "app:latest"}}
	images := map[string]string{"api": "sha256:built"}
	require.False(t, reviewedImageMatches(svc, nil, detail))
	require.True(t, reviewedImageMatches(svc, images, detail))
	svc.After = ""
	require.True(t, reviewedImageMatches(svc, images, detail))
	detail.Image = "sha256:different"
	svc.After = "app:latest"
	require.False(t, reviewedImageMatches(svc, images, detail))
	svc.Build = nil
	require.True(t, reviewedImageMatches(svc, nil, detail))
	detail.Config.Image = "app:other"
	require.False(t, reviewedImageMatches(svc, nil, detail))
}

func TestGitReviewRoutes(t *testing.T) {
	h, db, s, _, ep := setupGitStackUpdateTest(t, &mockStackGitService{})
	ep.URL = "unix:///var/run/docker.sock"
	require.NoError(t, db.Endpoint().UpdateEndpoint(ep.ID, ep))
	s.ProjectPath = t.TempDir()
	require.NoError(t, db.Stack().Update(s.ID, s))
	send := func(method, path, body string, admin bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/stacks/100/git/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		user := &portainer.User{ID: 1, Username: "admin", Role: portainer.AdministratorRole}
		r = r.WithContext(security.StoreRestrictedRequestContext(r, &security.RestrictedRequestContext{UserID: 1, User: user, IsAdmin: admin}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	settings := `{"Action":"settings","Enabled":true,"Paths":["app"]}`
	require.Equal(t, 403, send(http.MethodPost, "review", settings, false).Code)
	w := send(http.MethodPost, "review", settings, true)
	require.Less(t, w.Code, 300, w.Body.String())
	w = send(http.MethodGet, "deployments", "", true)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"ApprovalRequired":true`)
	require.NotContains(t, w.Body.String(), "keep-me")
	require.NotContains(t, w.Body.String(), "stored-valid-pat")
	require.Equal(t, 409, send(http.MethodPut, "redeploy?endpointId=10", "{}", true).Code)
	require.Equal(t, 409, send(http.MethodPost, "review", `{"Action":"approve","ID":"missing"}`, true).Code)
	require.NoError(t, runs.Update(db, s, func(j *runs.Journal) error {
		j.Pending = &runs.Candidate{ID: "old", Fingerprint: "different", Expires: time.Now().Add(time.Hour).Unix()}
		return nil
	}))
	require.Equal(t, 409, send(http.MethodPost, "review", `{"Action":"approve","ID":"old"}`, true).Code)
	require.Equal(t, 409, send(http.MethodPost, "review", `{"Action":"settings","Enabled":false}`, true).Code)
}

func TestDualReview(t *testing.T) {
	h, db, s, sourceID, _ := setupGitStackUpdateTest(t, &mockStackGitService{})
	s.GitApprovalRequired = true
	s.GitReviewPolicy = &portainer.GitReviewPolicy{DualApproval: true}
	target := &reviewTarget{stack: s, sourceID: sourceID, user: &security.RestrictedRequestContext{UserID: 1}}
	p := runs.Preview{Total: 1, Commit: "abc", Promotion: &runs.Promotion{RunID: "stage-1"}}
	j := runs.Journal{}
	savePreview(&j, target, &p, runs.New("preview", "admin"), "config")
	req := reviewRequest{ID: p.ID, Action: "approve"}
	require.False(t, canAct(target, j, req, "config"))
	require.True(t, canAct(target, j, reviewRequest{ID: p.ID, Action: "endorse"}, "config"))
	j.Pending.EndorserID = 1
	j.Pending.EndorsedBy = "admin"
	require.True(t, h.validEndorser(target, j.Pending))
	require.False(t, canAct(target, j, req, "config"))
	target.user.UserID = 2
	next := runs.Preview{Total: 1, Commit: p.Commit, Promotion: p.Promotion}
	savePreview(&j, target, &next, runs.New("preview", "admin2"), "config")
	require.True(t, next.CanFinalize)
	require.Equal(t, p.ID, next.ID)
	require.Equal(t, p.Expires, next.Expires)
	require.True(t, canAct(target, j, req, "config"))
	require.False(t, canAct(target, j, req, "updated"))
	require.False(t, canAct(target, j, reviewRequest{ID: p.ID, Action: "endorse"}, "config"))
	u, err := db.User().Read(1)
	require.NoError(t, err)
	u.Role = portainer.StandardUserRole
	require.NoError(t, db.User().Update(1, u))
	require.False(t, h.validEndorser(target, j.Pending))
	changed := runs.Preview{Total: 1, Commit: p.Commit, Promotion: &runs.Promotion{RunID: "stage-2"}}
	savePreview(&j, target, &changed, runs.New("preview", "admin2"), "config")
	require.NotEqual(t, p.ID, changed.ID)
	require.Empty(t, changed.EndorsedBy)
	require.False(t, changed.CanFinalize)
}
