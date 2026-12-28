package runs

import (
	"context"
	"regexp"
	"strconv"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
)

// Capture only the verified identity and correlation metadata. Do not attach
// request data, raw reasons, source URLs or credentials to a deployment.
func NewOperation(ctx context.Context, trigger, name string) Event {
	ev := New(trigger, name)
	ev.Bind(trace.Snapshot(ctx))
	return ev
}

func (ev *Event) ExecutingUser(user *portainer.User) {
	ev.executor = audit.Actor{Type: "user", ID: int(user.ID), Name: user.Username}
}

func (ev *Event) Bind(req audit.Event) {
	ev.CorrelationID = req.CorrelationID
	ev.actor = req.Actor
	ev.origin = req.Origin
}

// StackTarget is called only with metadata already resolved by the operation.
func StackTarget(ctx context.Context, s *portainer.Stack) {
	trace.Enrich(ctx, func(e *audit.Event) {
		e.StackID = int(s.ID)
		e.EnvironmentID = int(s.EndpointID)
		e.TargetID = strconv.Itoa(int(s.ID))
		e.TargetName = s.Name
		e.TargetType = "stack"
	})
}

var gitObject = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func (ev Event) operation(s *portainer.Stack) audit.Event {
	e := audit.Event{
		CorrelationID: ev.CorrelationID, RunID: ev.ID, Category: "deployment", Action: "deployment.run",
		Actor: ev.actor, Origin: ev.origin, TargetType: "stack", TargetID: strconv.Itoa(int(s.ID)), TargetName: s.Name,
		EnvironmentID: int(s.EndpointID), StackID: int(s.ID), Result: "unknown",
	}
	if e.CorrelationID == "" {
		e.CorrelationID = ev.ID
	}
	if gitObject.MatchString(ev.Commit) {
		e.Commit = ev.Commit
	}
	if e.Actor.Type == "" {
		e.Actor = audit.Actor{Type: "unknown"}
	}
	switch ev.Trigger {
	case "webhook", "schedule":
		e.Actor = audit.Actor{Type: "gitops", Name: "GitOps"}
		if ev.Trigger == "webhook" {
			e.Actor = audit.Actor{Type: "webhook", Name: "Webhook"}
		}
		if ev.executor.Type != "" && (ev.Status == "running" || ev.Status == "success" || ev.Status == "failed") {
			x := ev.executor
			e.ExecutedAs = &x
			if s.DeploymentIdentity != nil {
				e.HostID = s.DeploymentIdentity.DaemonID
			}
		} else if ev.Actor != "" && ev.Actor != "system" {
			x := audit.Actor{Type: "user", Name: ev.Actor}
			if s.DeploymentIdentity != nil {
				x.ID = int(s.DeploymentIdentity.UserID)
				e.HostID = s.DeploymentIdentity.DaemonID
			}
			e.ExecutedAs = &x
		}
	case "approve", "endorse", "retry":
		if ev.Status == "running" || ev.Status == "success" || ev.Status == "endorsed" || ev.Status == "failed" {
			person := e.Actor
			e.ApprovedBy = &person
		}
	case "settings":
		e.Action = "deployment.settings"
	case "reject":
		e.Action = "deployment.reject"
	case "preview":
		e.Action = "deployment.preview"
	}
	origin := e.Actor
	if ev.initiator.Type != "" {
		origin = ev.initiator
	}
	e.InitiatedBy = &origin
	switch ev.Status {
	case "running":
		e.Result = "accepted"
	case "success", "configured":
		e.Result = "succeeded"
	case "failed", "fetch failed":
		e.Result = "failed"
	case "detected":
		e.Action = "deployment.review"
		e.Result = "waiting"
	case "blocked":
		e.Result = "denied"
	case "rejected":
		e.Result = "succeeded"
	case "endorsed":
		e.Action = "deployment.endorse"
		e.Result = "waiting"
	case "skipped":
		e.Result = "cancelled"
	}
	if ev.Status == "fetch failed" {
		e.ReasonCode = "checkout_failed"
	}
	if ev.Status == "blocked" {
		e.ReasonCode = "policy_or_review_required"
	}
	if ev.Reason == "Deployment interrupted by restart. Inspect running services." {
		e.Result = "unknown"
		e.ReasonCode = "server_restarted"
	}
	if e.ExecutedAs == nil && (ev.Status == "running" || ev.Status == "success" || ev.Status == "failed") && (e.Actor.Type == "user" || e.Actor.Type == "api_token") {
		person := e.Actor
		e.ExecutedAs = &person
	}
	return e
}

// DeploymentContext binds build and admission steps to the persisted run ID.
func (ev Event) DeploymentContext(ctx context.Context, s *portainer.Stack) context.Context {
	if !audit.EnabledFor("deployment") {
		return ctx
	}
	return trace.WithOperation(ctx, ev.operation(s))
}

func (ev *Event) Continue(previous *Candidate) {
	ev.CorrelationID = previous.CorrelationID
	ev.initiator = previous.InitiatedBy
}

// Correlate a preview with a validated checkout of the exact detected commit.
// An unrelated old checkout must never become the new run's initiator.
func (ev *Event) FollowDetection(previous *Event, s *portainer.Stack) {
	if previous == nil || previous.Status != "detected" || (previous.Trigger != "webhook" && previous.Trigger != "schedule") ||
		previous.SourceID != ev.SourceID || previous.Ref != ev.Ref || previous.Commit == "" || previous.Commit != ev.Commit {
		return
	}
	detected := previous.operation(s)
	ev.CorrelationID = detected.CorrelationID
	ev.initiator = detected.Actor
}

func (ev Event) Remember(c *Candidate) {
	c.CorrelationID = ev.CorrelationID
	if c.CorrelationID == "" {
		c.CorrelationID = ev.ID
	}
	c.InitiatedBy = ev.initiator
	if c.InitiatedBy.Type == "" {
		c.InitiatedBy = ev.actor
	}
}
