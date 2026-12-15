package deployments

import (
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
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
