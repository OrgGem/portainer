package stacks

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/gitops/runs"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

func (t *reviewTarget) dual() bool {
	return t.stack.GitReviewPolicy != nil && t.stack.GitReviewPolicy.DualApproval
}

func (h *Handler) reviewSettings(w http.ResponseWriter, r *http.Request, t *reviewTarget, req reviewRequest, event runs.Event) *httperror.HandlerError {
	s := t.stack
	if req.Enabled == nil || !runs.ValidPaths(req.Paths) {
		return httperror.BadRequest("Use repository-relative paths without traversal", nil)
	}
	if req.Mode == "" && !*req.Enabled && s.GitApprovalRequired && (s.AutoUpdate != nil || t.scheduled) {
		return httperror.Conflict("Turn off stack and source automatic updates before disabling approval", nil)
	}
	if s.GitReviewPolicy != nil && req.Policy == nil {
		return httperror.Conflict("Reload current review settings before changing policy", nil)
	}
	if req.Policy != nil {
		if *req.Policy == (portainer.GitReviewPolicy{}) {
			req.Policy = nil
		} else if !*req.Enabled || !runs.ValidPolicy(*req.Policy) {
			return httperror.BadRequest("Enable manual approval and provide valid CI trust settings for signed releases", nil)
		}
	}
	s.GitApprovalRequired, s.GitWatchPaths, s.GitReviewPolicy = *req.Enabled, req.Paths, req.Policy
	if req.Policy != nil && req.Policy.PromoteFrom != 0 {
		if _, err := h.staging(r, t); err != nil {
			return err
		}
	}
	if err := runs.Update(h.DataStore, s, func(j *runs.Journal) error { j.Pending = nil; return nil }); err != nil {
		return httperror.InternalServerError("Cannot expire preview", err)
	}
	s.DeploymentRevision++
	if err := h.DataStore.Stack().Update(s.ID, s); err != nil {
		return httperror.InternalServerError("Cannot save review settings", err)
	}
	reason := "Review settings updated"
	if req.Mode != "" {
		reason = "Deployment mode set to " + s.DeploymentMode
	}
	runs.Record(h.DataStore, s, event, "configured", reason)
	return response.Empty(w)
}

// A staging stack is independently authorized on the same Docker environment.
// Promotion chains and cycles are not supported.
func (h *Handler) staging(r *http.Request, t *reviewTarget) (*portainer.Stack, *httperror.HandlerError) {
	policy := t.stack.GitReviewPolicy
	if policy.PromoteFrom == t.stack.ID {
		return nil, httperror.BadRequest("Select a separate staging stack", nil)
	}
	src, e := h.reviewStack(r, policy.PromoteFrom)
	if e != nil {
		return nil, e
	}
	s := src.stack
	other := s.GitReviewPolicy
	if s.EndpointID != t.stack.EndpointID || !s.GitApprovalRequired || other == nil || other.PromoteFrom != 0 ||
		other.PublicKey != policy.PublicKey || other.Workflow != policy.Workflow || other.Repository != policy.Repository {
		return nil, httperror.Conflict("Choose a staging stack on this host with the same CI trust settings", nil)
	}
	return s, nil
}

func (h *Handler) validEndorser(t *reviewTarget, c *runs.Candidate) bool {
	return h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		u, err := tx.User().Read(c.EndorserID)
		if err != nil || u.Role != portainer.AdministratorRole || u.Username != c.EndorsedBy {
			return errors.New("first approval revoked")
		}
		cfg, id, err := loadGitConfigForStack(tx, source.NewUserContext(u, nil), t.stack.WorkflowID, t.stack.ID)
		if err != nil || cfg == nil || id != t.sourceID {
			return errors.New("source access revoked")
		}
		return nil
	}) == nil
}

func promotionRun(p runs.Preview) string {
	if p.Promotion == nil {
		return ""
	}
	return p.Promotion.RunID
}

// An endorsed candidate can be reviewed by another administrator without
// extending the deadline or losing the first approval.
func savePreview(j *runs.Journal, t *reviewTarget, p *runs.Preview, event runs.Event, fingerprint string) {
	event.Status, event.Reason = p.Outcome(t.stack)
	if audit.EnabledFor("deployment") {
		event.FollowDetection(j.LastDetected, t.stack)
	}
	c := j.Pending
	j.Pending = nil
	if event.Status == "detected" && t.stack.GitApprovalRequired {
		if !t.dual() || c == nil || c.EndorserID == 0 || c.Expires <= time.Now().Unix() || c.Commit != p.Commit ||
			c.Fingerprint != fingerprint || c.PromotionRun != promotionRun(*p) {
			c = &runs.Candidate{ID: uuid.NewString(), Commit: p.Commit, Expires: time.Now().Add(15 * time.Minute).Unix(), Fingerprint: fingerprint, PromotionRun: promotionRun(*p)}
			if audit.EnabledFor("deployment") {
				event.Remember(c)
			}
		} else {
			event.Continue(c)
		}
		j.Pending = c
		p.ID, p.Expires, p.EndorsedBy = c.ID, c.Expires, c.EndorsedBy
		p.CanFinalize = !t.dual() || c.EndorserID != 0 && c.EndorserID != t.user.UserID
	}
	j.Put(event)
}

func canAct(t *reviewTarget, j runs.Journal, req reviewRequest, fingerprint string) bool {
	c := j.Pending
	if c == nil || c.ID != req.ID || c.Expires <= time.Now().Unix() || c.Fingerprint != fingerprint {
		return false
	}
	switch req.Action {
	case "reject":
		return true
	case "endorse":
		return t.dual() && c.EndorserID == 0
	case "retry":
		if j.LastAttempt == nil || j.LastAttempt.Status != "failed" || j.LastAttempt.Commit != c.Commit {
			return false
		}
	}
	return !t.dual() || c.EndorserID != 0 && c.EndorserID != t.user.UserID
}
