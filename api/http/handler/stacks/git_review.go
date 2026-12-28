package stacks

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/source"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/git"
	gittypes "github.com/portainer/portainer/api/git/types"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/gitops/workflows"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/stackutils"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/segmentio/encoding/json"
)

type reviewTarget struct {
	stack     *portainer.Stack
	endpoint  *portainer.Endpoint
	user      *security.RestrictedRequestContext
	cfg       *gittypes.RepoConfig
	sourceID  portainer.SourceID
	scheduled bool
	interval  string
	agentHost string
}

// Bind an Agent approval to the actual Docker daemon, not just a reusable
// environment ID. Fetching history and disabling approval work while offline.
func (h *Handler) reviewFingerprint(ctx context.Context, t *reviewTarget) (string, error) {
	fingerprint, err := runs.Fingerprint(t.stack, t.cfg, t.sourceID)
	if err != nil || t.endpoint.Type != portainer.AgentOnDockerEnvironment {
		return fingerprint, err
	}
	host, err := h.standaloneHost(ctx, t.endpoint)
	if err != nil {
		return "", err
	}
	t.agentHost = host
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fingerprint+"\x00"+t.endpoint.URL+"\x00"+host))), nil
}

func (h *Handler) reviewTarget(r *http.Request) (*reviewTarget, *httperror.HandlerError) {
	id, err := request.RetrieveNumericRouteVariableValue(r, "id")
	if err != nil {
		return nil, httperror.BadRequest("Invalid stack ID", err)
	}
	return h.reviewStack(r, portainer.StackID(id))
}

func (h *Handler) reviewStack(r *http.Request, id portainer.StackID) (*reviewTarget, *httperror.HandlerError) {
	s, err := h.DataStore.Stack().Read(id)
	if err != nil {
		return nil, httperror.NotFound("Stack unavailable", err)
	}
	if s.WorkflowID == 0 || s.Type != portainer.DockerComposeStack || s.FromAppTemplate {
		return nil, httperror.BadRequest("A Git Compose stack is required", nil)
	}
	user, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil {
		return nil, httperror.Forbidden("Authentication required", err)
	}
	endpoint, err := h.DataStore.Endpoint().Endpoint(s.EndpointID)
	if err != nil {
		return nil, httperror.NotFound("Environment unavailable", err)
	}
	if err = h.requestBouncer.AuthorizedEndpointOperation(r, endpoint); err != nil {
		return nil, httperror.Forbidden("Environment access denied", err)
	}
	control, err := h.DataStore.ResourceControl().ResourceControlByResourceIDAndType(stackutils.ResourceControlID(s.EndpointID, s.Name), portainer.StackResourceControl)
	if err != nil {
		return nil, httperror.InternalServerError("Cannot read ownership", err)
	}
	if ok, err := h.userCanAccessStack(user, s, control); err != nil || !ok {
		return nil, httperror.Forbidden("Stack access denied", err)
	}
	if r.Method != http.MethodGet {
		if !user.IsAdmin {
			return nil, httperror.Forbidden("Administrator required", nil)
		}
		if ok, err := h.userCanManageStacks(user, endpoint); err != nil || !ok {
			return nil, httperror.Forbidden("Stack management denied", err)
		}
		if !standaloneDeploymentSupported(endpoint) {
			return nil, httperror.BadRequest("Review requires Docker Standalone via Local or Agent", nil)
		}
		if s.Status == portainer.StackStatusDeploying {
			return nil, httperror.Conflict("Stack deployment in progress", nil)
		}
	}
	t := &reviewTarget{stack: s, endpoint: endpoint, user: user}
	err = h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		current, err := tx.User().Read(user.UserID)
		if err != nil {
			return err
		}
		if r.Method != http.MethodGet && current.Role != portainer.AdministratorRole {
			return errors.New("administrator required")
		}
		src, file, err := workflows.GitSourceAndArtifactForStack(tx, source.NewUserContext(current, user.UserMemberships), s.WorkflowID, s.ID)
		if err != nil || src == nil {
			return err
		}
		t.cfg, t.sourceID = workflows.MergeSourceAndFile(src, file), src.ID
		t.scheduled, t.interval = src.Interval != "", src.Interval
		return nil
	})
	if err != nil || t.cfg == nil {
		return nil, httperror.Forbidden("Git source unavailable", nil)
	}
	return t, nil
}

type gitDeploymentPage struct {
	deploymentSettings
	deploymentPage
	Policy           *portainer.GitReviewPolicy `json:",omitempty"`
	AwaitingReview   string                     `json:",omitempty"`
	LastDetected     *runs.Event
	ApprovalRequired bool
	WatchPaths       []string
	CanReview        bool
	Deployed         string
}

func (h *Handler) gitDeployments(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	t, e := h.reviewTarget(r)
	if e != nil {
		return e
	}
	j, err := runs.Read(h.DataStore, t.stack)
	if err != nil {
		return httperror.InternalServerError("Cannot read deployment history", err)
	}
	page := gitDeploymentPage{deploymentPage: h.historyPage(r, t.endpoint, t.stack, t.user, j), LastDetected: j.LastDetected}
	page.ApprovalRequired = t.stack.GitApprovalRequired
	page.WatchPaths = t.stack.GitWatchPaths
	page.CanReview = t.user.IsAdmin && standaloneDeploymentSupported(t.endpoint)
	page.deploymentSettings, err = h.deploymentSettings(t, page.CanReview)
	if err != nil {
		return httperror.InternalServerError("Cannot read deployment settings", err)
	}
	if page.CanReview {
		page.Policy = t.stack.GitReviewPolicy
		if j.Pending != nil && j.Pending.Expires > time.Now().Unix() {
			page.AwaitingReview = j.Pending.EndorsedBy
		}
	}
	if j.LastSuccess != nil {
		page.Deployed = j.LastSuccess.Commit
	} else if t.stack.Status == portainer.StackStatusActive {
		page.Deployed = t.cfg.ConfigHash
		if info := t.stack.CurrentDeploymentInfo; info != nil {
			page.Deployed = info.ConfigHash
		}
	}
	return response.JSON(w, page)
}

type reviewRequest struct {
	Mode       string
	Revision   *int
	IdentityID portainer.UserID
	Policy     *portainer.GitReviewPolicy
	Action     string
	ID         string
	Enabled    *bool
	Paths      []string
}

func (h *Handler) gitReview(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	t, e := h.reviewTarget(r)
	if e != nil {
		return e
	}
	s := t.stack
	var req reviewRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return httperror.BadRequest("Invalid review request", err)
	}
	runs.StackTarget(r.Context(), s)
	event := runs.NewOperation(r.Context(), req.Action, t.user.User.Username)
	event.Ref, event.SourceID = t.cfg.ReferenceName, t.sourceID
	switch req.Action {
	case "settings":
		oldMode, oldApproval, oldIdentity := s.DeploymentMode, s.GitApprovalRequired, s.DeploymentIdentity
		if e := h.setDeploymentMode(r, t, &req); e != nil {
			return e
		}
		if req.Enabled != nil && *req.Enabled && t.endpoint.Type == portainer.AgentOnDockerEnvironment {
			if _, err := h.reviewFingerprint(r.Context(), t); err != nil {
				return httperror.Conflict("Connect the Agent to a Docker Standalone host before enabling approval", nil)
			}
		}
		err := h.reviewSettings(w, r, t, req, event)
		if err == nil {
			trace.Enrich(r.Context(), func(e *audit.Event) {
				e.Action = "deployment.settings"
				trace.Change(e, "deploymentMode", oldMode, s.DeploymentMode)
				trace.Change(e, "approvalRequired", strconv.FormatBool(oldApproval), strconv.FormatBool(s.GitApprovalRequired))
				var oldID, newID int
				if oldIdentity != nil {
					oldID = int(oldIdentity.UserID)
				}
				if s.DeploymentIdentity != nil {
					newID = int(s.DeploymentIdentity.UserID)
				}
				trace.ChangeInt(e, "deploymentIdentityId", oldID, newID)
				e.Revision = strconv.Itoa(s.DeploymentRevision)
			})
		}
		return err
	case "preview", "endorse", "reject", "approve", "retry":
	default:
		return httperror.BadRequest("Unknown review action", nil)
	}
	if s.ProjectPath == "" || !filepath.IsLocal(s.EntryPoint) || t.cfg.ConfigFilePath != s.EntryPoint {
		return httperror.Conflict("Check the stack entry point", nil)
	}
	fingerprint, err := h.reviewFingerprint(r.Context(), t)
	if err != nil {
		if t.endpoint.Type == portainer.AgentOnDockerEnvironment {
			return httperror.Conflict("Cannot verify the Docker Standalone Agent. Reconnect and check changes again.", nil)
		}
		return httperror.InternalServerError("Cannot identify stack version", err)
	}
	var candidate *runs.Candidate
	if req.Action != "preview" {
		j, err := runs.Read(h.DataStore, s)
		if err != nil {
			return httperror.InternalServerError("Cannot read review", err)
		}
		if !s.GitApprovalRequired || !canAct(t, j, req, fingerprint) {
			return httperror.Conflict("Review expired, changed, used or requires another administrator. Check changes again.", nil)
		}
		candidate = j.Pending
		event.Continue(candidate)
		trace.Enrich(r.Context(), func(e *audit.Event) {
			e.Action = "deployment." + req.Action
			e.CorrelationID = event.CorrelationID
			e.RunID = event.ID
		})
		event.Commit, event.EndorsedBy = candidate.Commit, candidate.EndorsedBy
		if req.Action == "reject" {
			event.Status, event.Reason = "rejected", "Review rejected"
			if err := runs.Update(h.DataStore, s, func(j *runs.Journal) error { j.Pending = nil; j.Put(event); return nil }); err != nil {
				return httperror.InternalServerError("Cannot reject review", err)
			}
			trace.Handled(r.Context())
			return response.Empty(w)
		}
		if req.Action != "endorse" {
			// Consume before fetching, even when a moved branch or fetch failure blocks deployment.
			if err := runs.Update(h.DataStore, s, func(j *runs.Journal) error { j.Pending = nil; return nil }); err != nil {
				return httperror.InternalServerError("Cannot consume review", err)
			}
		}
	}
	tmp, err := os.MkdirTemp(filepath.Dir(filepath.Clean(s.ProjectPath)), ".review-")
	if err != nil {
		return httperror.InternalServerError("Cannot prepare review directory", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	dir := filesystem.JoinPaths(tmp, "checkout")
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	sha, err := git.CheckoutForReview(ctx, dir, t.cfg)
	if err != nil {
		trace.Handled(r.Context())
		runs.Record(h.DataStore, s, event, "fetch failed", "Unable to check out source")
		return httperror.BadRequest("Git checkout failed. Check the source and branch.", nil)
	}
	if candidate != nil && event.Commit != sha {
		event.Commit = sha
		trace.Handled(r.Context())
		runs.Record(h.DataStore, s, event, "blocked", "Branch moved after preview")
		return httperror.Conflict("Branch moved. Review the latest commit.", nil)
	}
	event.Commit = sha
	preview, err := runs.Compare(s, dir, sha)
	if err != nil {
		trace.Handled(r.Context())
		runs.Record(h.DataStore, s, event, "blocked", "Repository comparison failed")
		return httperror.BadRequest("Cannot compare the repository with the deployed checkout", nil)
	}
	event.CI = preview.CI
	if policy := s.GitReviewPolicy; policy != nil && policy.PromoteFrom != 0 && preview.Blocked == "" {
		if checkErr := func() *httperror.HandlerError {
			unlock, ok := runs.TryLock(policy.PromoteFrom)
			if !ok {
				return httperror.Conflict("Staging is busy. Check changes again.", nil)
			}
			defer unlock()
			staging, e := h.staging(r, t)
			if e != nil {
				return e
			}
			journal, err := runs.Read(h.DataStore, staging)
			if err != nil {
				return httperror.InternalServerError("Cannot read staging history", err)
			}
			preview.CheckPromotion(staging, journal)
			event.Promotion = preview.Promotion
			return nil
		}(); checkErr != nil {
			return checkErr
		}
	}
	if candidate == nil {
		err = runs.Update(h.DataStore, s, func(j *runs.Journal) error { savePreview(j, t, &preview, event, fingerprint); return nil })
		if err != nil {
			return httperror.InternalServerError("Cannot save preview", err)
		}
		trace.Handled(r.Context())
		return response.JSON(w, preview)
	}
	if preview.Blocked != "" {
		trace.Handled(r.Context())
		runs.Record(h.DataStore, s, event, "blocked", preview.Blocked)
		return httperror.Conflict(preview.Blocked, nil)
	}
	live, e := h.reviewTarget(r)
	if e != nil {
		return e
	}
	current, err := h.reviewFingerprint(r.Context(), live)
	if err != nil || current != fingerprint || live.endpoint.URL != t.endpoint.URL {
		trace.Handled(r.Context())
		runs.Record(h.DataStore, s, event, "blocked", "Stack changed during checkout")
		return httperror.Conflict("Stack changed during checkout. Review again.", nil)
	}
	if candidate.Expires <= time.Now().Unix() || candidate.PromotionRun != promotionRun(preview) {
		trace.Handled(r.Context())
		runs.Record(h.DataStore, s, event, "blocked", "Review expired or staging deployment changed")
		return httperror.Conflict("Review expired or staging changed. Check changes again.", nil)
	}
	if req.Action == "endorse" {
		candidate.EndorserID, candidate.EndorsedBy = t.user.UserID, event.Actor
		event.Status, event.Reason = "endorsed", "Waiting for a second administrator"
		if err := runs.Update(h.DataStore, s, func(j *runs.Journal) error { j.Pending = candidate; j.Put(event); return nil }); err != nil {
			return httperror.InternalServerError("Cannot save first approval", err)
		}
		trace.Handled(r.Context())
		return response.Empty(w)
	}
	if t.dual() && !h.validEndorser(live, candidate) {
		trace.Handled(r.Context())
		runs.Record(h.DataStore, s, event, "blocked", "First approval no longer authorized")
		return httperror.Conflict("First approval no longer authorized. Review again.", nil)
	}
	trace.Handled(r.Context())
	return h.deployReviewed(w, live, event, dir, preview.Services)
}
