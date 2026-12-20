package deployments

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/gitops/credentials"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/internal/testhelpers"
	"github.com/stretchr/testify/require"
)

func TestApprovalDetectsWithoutDeploy(t *testing.T) {
	for _, trigger := range []string{"schedule", "webhook"} {
		t.Run(trigger, func(t *testing.T) {
			db, id := setupRedeployStore(t, portainer.DockerComposeStack, 77)
			stack, err := db.Stack().Read(id)
			require.NoError(t, err)
			stack.GitApprovalRequired = true
			if trigger == "webhook" {
				stack.AutoUpdate = &portainer.AutoUpdateSettings{Webhook: "test"}
			}
			require.NoError(t, db.Stack().Update(id, stack))
			if trigger == "webhook" {
				require.NoError(t, RedeployFromWebhook(t.Context(), id, nil, db, testhelpers.NewGitService(nil, "newHash"), nil, GitPush{WebhookID: "test"}))
			} else {
				require.NoError(t, RedeployWhenChanged(t.Context(), id, nil, db, testhelpers.NewGitService(nil, "newHash"), nil))
			}
			require.Eventually(t, func() bool {
				j, err := runs.Read(db, stack)
				return err == nil && j.LastDetected != nil && j.LastDetected.Commit == "newHash" && j.LastDetected.Trigger == trigger && j.LastAttempt == nil
			}, time.Second, 10*time.Millisecond)
			live, err := db.Stack().Read(id)
			require.NoError(t, err)
			require.Nil(t, live.CurrentDeploymentInfo)
		})
	}
}

func TestInterruptedRun(t *testing.T) {
	db, id := setupRedeployStore(t, portainer.DockerComposeStack, 77)
	s, err := db.Stack().Read(id)
	require.NoError(t, err)
	event := runs.New("approve", "admin")
	runs.Record(db, s, event, "running", "Deploying")
	require.NoError(t, runs.Recover(db))
	require.NoError(t, runs.Recover(db))
	j, err := runs.Read(db, s)
	require.NoError(t, err)
	require.Len(t, j.Events, 1)
	require.Equal(t, "failed", j.LastAttempt.Status)
	require.Nil(t, j.LastSuccess)
}

type approvalCredentialGit struct {
	portainer.GitService
	token, commit string
}

func (g approvalCredentialGit) LatestCommitID(_ context.Context, repo, _, username, token string, skipTLS bool) (string, error) {
	if repo != "https://github.com/team/app" || username != "bot" || token != g.token || skipTLS {
		return "", errors.New("expected current saved credentials")
	}
	return g.commit, nil
}

func TestApprovalPollAndWebhookReloadSavedCredentials(t *testing.T) {
	db, id := setupRedeployStore(t, portainer.DockerComposeStack, 78)
	stack, err := db.Stack().Read(id)
	require.NoError(t, err)
	stack.GitApprovalRequired = true
	stack.AutoUpdate = &portainer.AutoUpdateSettings{Webhook: "test"}
	require.NoError(t, db.Stack().Update(id, stack))

	cred := &credentials.Credential{Name: "GitHub", ServerURL: "https://github.com", Provider: "github", Username: "bot"}
	save := func(token string) {
		t.Helper()
		require.NoError(t, db.Connection().UpdateTx(func(tx portainer.Transaction) error {
			return credentials.New(db.Connection()).Save(tx, cred, token)
		}))
	}
	save("test-initial-token")
	wf, err := db.Workflow().Read(stack.WorkflowID)
	require.NoError(t, err)
	src, err := db.Source().Read(adminUserContext, wf.Artifacts[0].Files[0].SourceID)
	require.NoError(t, err)
	src.Git.URL = "https://github.com/team/app"
	src.Git.Authentication = &gittypes.GitAuthentication{GitCredentialID: cred.ID}
	require.NoError(t, db.Source().Update(adminUserContext, src.ID, src))

	poll := approvalCredentialGit{token: "test-initial-token", commit: "first"}
	require.NoError(t, RedeployWhenChanged(t.Context(), id, nil, db, poll, nil))
	j, err := runs.Read(db, stack)
	require.NoError(t, err)
	require.NotNil(t, j.LastDetected)
	require.Equal(t, "first", j.LastDetected.Commit)

	save("test-rotated-token")
	hook := approvalCredentialGit{token: "test-rotated-token", commit: "second"}
	require.NoError(t, RedeployFromWebhook(t.Context(), id, nil, db, hook, nil, GitPush{WebhookID: "test"}))
	require.Eventually(t, func() bool {
		j, err := runs.Read(db, stack)
		return err == nil && j.LastDetected != nil && j.LastDetected.Commit == "second"
	}, 2*time.Second, 10*time.Millisecond)

	j, err = runs.Read(db, stack)
	require.NoError(t, err)
	require.Nil(t, j.LastAttempt)
	data, err := json.Marshal(j)
	require.NoError(t, err)
	require.NotContains(t, string(data), "test-initial-token")
	require.NotContains(t, string(data), "test-rotated-token")
}
