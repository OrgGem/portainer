package deployments

import (
	"testing"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/internal/testhelpers"
	"github.com/stretchr/testify/require"
)

func TestPushRef(t *testing.T) {
	for _, tc := range []struct {
		tracked, pushed string
		skip            bool
	}{
		{"refs/heads/main", "refs/heads/dev", true},
		{"main", "feature/a", true},
		{"release/a", "refs/heads/release/a", false},
		{"refs/heads/main", "main", false},
		{"refs/heads/main", "refs/tags/v1", false},
		{"refs/tags/v1", "refs/heads/main", false},
		{"main", "", false}, {"", "refs/heads/dev", false}, {"HEAD", "refs/heads/dev", false},
	} {
		require.Equal(t, tc.skip, GitPush{Ref: tc.pushed}.unrelated(tc.tracked), "%s vs %s", tc.tracked, tc.pushed)
	}
}

func TestWebhookBoundedRefresh(t *testing.T) {
	var q webhookQueue
	started := make(chan struct{})
	release := make(chan struct{})
	received := make(chan string, 8)
	q.submit(1, webhookJob{"first", func() { close(started); <-release }})
	<-started
	submit := func(id portainer.StackID, name string) { q.submit(id, webhookJob{name, func() { received <- name }}) }
	submit(1, "first")
	submit(1, "second")
	submit(1, "third")
	submit(1, "first")
	submit(2, "other stack")
	select {
	case got := <-received:
		require.Equal(t, "other stack", got)
	case <-time.After(2 * time.Second):
		t.Fatal("independent stack blocked")
	}
	close(release)
	require.Eventually(t, func() bool { q.mu.Lock(); defer q.mu.Unlock(); return len(q.flights) == 0 }, 2*time.Second, time.Millisecond)
	require.Len(t, received, 1)
	require.Equal(t, "third", <-received)
}

func TestWebhookFiltersBeforeGitAndRetainsApproval(t *testing.T) {
	db, id := setupRedeployStore(t, portainer.DockerComposeStack, 171)
	s, err := db.Stack().Read(id)
	require.NoError(t, err)
	s.GitApprovalRequired = true
	s.AutoUpdate = &portainer.AutoUpdateSettings{Webhook: "demo"}
	require.NoError(t, db.Stack().Update(id, s))
	wf, err := db.Workflow().Read(s.WorkflowID)
	require.NoError(t, err)
	wf.Artifacts[0].Files[0].Ref = "refs/heads/release"
	require.NoError(t, db.Workflow().Update(wf.ID, wf))
	// No Git client or deployer is needed for a mismatch.
	require.NoError(t, RedeployFromWebhook(t.Context(), id, nil, db, nil, nil, GitPush{WebhookID: "DEMO", Ref: "refs/heads/main"}))
	j, err := runs.Read(db, s)
	require.NoError(t, err)
	require.Len(t, j.Events, 1)
	require.Equal(t, "skipped", j.Events[0].Status)
	require.Equal(t, "Push to another branch", j.Events[0].Reason)
	require.Equal(t, "refs/heads/release", j.Events[0].Ref)
	require.Error(t, RedeployFromWebhook(t.Context(), id, nil, db, nil, nil, GitPush{WebhookID: "replaced", Ref: "release"}))
	require.NoError(t, RedeployFromWebhook(t.Context(), id, nil, db, testhelpers.NewGitService(nil, "verified"), nil, GitPush{WebhookID: "demo", Ref: "release"}))
	require.Eventually(t, func() bool {
		j, err := runs.Read(db, s)
		return err == nil && j.LastDetected != nil && j.LastDetected.Commit == "verified" && j.LastAttempt == nil
	}, time.Second, 10*time.Millisecond)
}
