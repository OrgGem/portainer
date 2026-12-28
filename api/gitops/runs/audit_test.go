package runs

import (
	"encoding/json"
	"strings"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/stretchr/testify/require"
)

func TestWebhookApprovalCorrelationSurvivesJournalSerialization(t *testing.T) {
	s := &portainer.Stack{ID: 32, Name: "billing", EndpointID: 7}
	detected := New("webhook", "system")
	detected.Status = "detected"
	detected.Commit = strings.Repeat("a", 40)
	detected.CorrelationID = "request-id"
	detected.Ref = "ignored URL secret"
	detected.Reason = "ignored private output"
	detected.SourceID = 19
	previous := detected.operation(s)
	require.Equal(t, "webhook", previous.Actor.Type)
	preview := New("preview", "linh")
	preview.Bind(audit.Event{Actor: audit.Actor{ID: 8, Type: "user", Name: "linh"}, Origin: "192.0.2.1", CorrelationID: "preview-id"})
	preview.Commit, preview.SourceID, preview.Ref = detected.Commit, detected.SourceID, detected.Ref
	preview.FollowDetection(&detected, s)
	var candidate Candidate
	preview.Remember(&candidate)
	raw, err := json.Marshal(candidate)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "192.0.2")
	require.NotContains(t, string(raw), "private output")
	require.NotContains(t, string(raw), "secret")
	var resumed Candidate
	require.NoError(t, json.Unmarshal(raw, &resumed))
	approve := New("approve", "ops")
	approve.Bind(audit.Event{Actor: audit.Actor{ID: 9, Type: "api_token", Name: "ops"}, CorrelationID: "approval-id"})
	approve.Continue(&resumed)
	approve.Commit = preview.Commit
	approve.Status = "success"
	result := approve.operation(s)
	require.Equal(t, previous.CorrelationID, result.CorrelationID)
	require.Equal(t, "succeeded", result.Result)
	require.Equal(t, "webhook", result.InitiatedBy.Type)
	require.Equal(t, "api_token", result.ApprovedBy.Type)
	require.Equal(t, 9, result.ExecutedAs.ID)
	require.Equal(t, approve.ID, result.RunID)
	require.Equal(t, 32, result.StackID)
	require.Equal(t, 7, result.EnvironmentID)
	raw, err = json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "private output")
	require.NotContains(t, string(raw), "secret")
}

func TestNoAttributionToStackOwnerOrMismatchedCheckout(t *testing.T) {
	s := &portainer.Stack{ID: 4, CreatedBy: "root"}
	ev := New("schedule", "system")
	ev.Status = "detected"
	ev.Commit = "bad %commit"
	row := ev.operation(s)
	require.Empty(t, row.Commit)
	require.Equal(t, "gitops", row.Actor.Type)
	require.Nil(t, row.ExecutedAs)
	require.NotEqual(t, "root", row.Actor.Name)
	preview := New("preview", "operator")
	preview.Commit = strings.Repeat("c", 40)
	preview.FollowDetection(&ev, s)
	require.Equal(t, preview.ID, preview.operation(s).CorrelationID)
	ev.Actor = "deploy-service"
	ev.Status = "running"
	ev.ExecutingUser(&portainer.User{ID: 11, Username: "deploy-service"})
	require.Equal(t, 11, ev.operation(s).ExecutedAs.ID)
	ev.Status = "failed"
	ev.Reason = "Deployment interrupted by restart. Inspect running services."
	require.Equal(t, "unknown", ev.operation(s).Result)
}
