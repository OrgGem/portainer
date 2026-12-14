package stacks

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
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
}

func localDocker(endpoint *portainer.Endpoint) bool {
	return endpoint.Type == portainer.DockerEnvironment && strings.HasPrefix(endpoint.URL, "unix://")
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
	if ok, err := h.userCanAccessStack(user, control); err != nil || !ok {
		return nil, httperror.Forbidden("Stack access denied", err)
	}
	if r.Method != http.MethodGet {
		if !user.IsAdmin {
			return nil, httperror.Forbidden("Administrator required", nil)
		}
		if ok, err := h.userCanManageStacks(user, endpoint); err != nil || !ok {
			return nil, httperror.Forbidden("Stack management denied", err)
		}
		if !localDocker(endpoint) {
			return nil, httperror.BadRequest("Review requires local Docker Standalone", nil)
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
		t.scheduled = src.Interval != ""
		return nil
	})
	if err != nil || t.cfg == nil {
		return nil, httperror.Forbidden("Git source unavailable", nil)
	}
	return t, nil
}

type deploymentPage struct {
	GrafanaLinks                           map[string]string          `json:",omitempty"`
	Policy                                 *portainer.GitReviewPolicy `json:",omitempty"`
	AwaitingReview                         string                     `json:",omitempty"`
	Events                                 []runs.Event
	Total                                  int
	LastDetected, LastAttempt, LastSuccess *runs.Event
	ApprovalRequired                       bool
	WatchPaths                             []string
	CanReview                              bool
	Deployed                               string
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
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	offset = max(0, min(offset, len(j.Events)))
	page := deploymentPage{
		Events: j.Events[offset:min(offset+10, len(j.Events))],
		Total:  len(j.Events), LastDetected: j.LastDetected, LastAttempt: j.LastAttempt,
		LastSuccess: j.LastSuccess, ApprovalRequired: t.stack.GitApprovalRequired,
		WatchPaths: t.stack.GitWatchPaths, CanReview: t.user.IsAdmin && localDocker(t.endpoint),
	}
	if h.exports != nil && security.ScopedEnvironmentAdmin(t.user, t.endpoint.ID) && localDocker(t.endpoint) {
		if target, ok := h.exports.search[t.endpoint.ID]; ok {
			page.GrafanaLinks = make(map[string]string)
			for _, event := range page.Events {
				if event.Started > 0 && (event.Status == "running" || event.Status == "success" || event.Status == "failed") {
					page.GrafanaLinks[event.ID] = target.Dashboard(t.stack.ID, "", "", event.Started, event.Finished)
				}
			}
		}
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
	Policy  *portainer.GitReviewPolicy
	Action  string
	ID      string
	Enabled *bool
	Paths   []string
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
	event := runs.New(req.Action, t.user.User.Username)
	event.Ref, event.SourceID = t.cfg.ReferenceName, t.sourceID
	switch req.Action {
	case "settings":
		return h.reviewSettings(w, r, t, req, event)
	case "preview", "endorse", "reject", "approve", "retry":
	default:
		return httperror.BadRequest("Unknown review action", nil)
	}
	if s.ProjectPath == "" || !filepath.IsLocal(s.EntryPoint) || t.cfg.ConfigFilePath != s.EntryPoint {
		return httperror.Conflict("Check the stack entry point", nil)
	}
	fingerprint, err := runs.Fingerprint(s, t.cfg, t.sourceID)
	if err != nil {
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
		event.Commit, event.EndorsedBy = candidate.Commit, candidate.EndorsedBy
		if req.Action == "reject" {
			event.Status, event.Reason = "rejected", "Review rejected"
			if err := runs.Update(h.DataStore, s, func(j *runs.Journal) error { j.Pending = nil; j.Put(event); return nil }); err != nil {
				return httperror.InternalServerError("Cannot reject review", err)
			}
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
		runs.Record(h.DataStore, s, event, "fetch failed", "Unable to check out source")
		return httperror.BadRequest("Git checkout failed. Check the source and branch.", nil)
	}
	if candidate != nil && event.Commit != sha {
		event.Commit = sha
		runs.Record(h.DataStore, s, event, "blocked", "Branch moved after preview")
		return httperror.Conflict("Branch moved. Review the latest commit.", nil)
	}
	event.Commit = sha
	preview, err := runs.Compare(s, dir, sha)
	if err != nil {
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
		return response.JSON(w, preview)
	}
	if preview.Blocked != "" {
		runs.Record(h.DataStore, s, event, "blocked", preview.Blocked)
		return httperror.Conflict(preview.Blocked, nil)
	}
	live, e := h.reviewTarget(r)
	if e != nil {
		return e
	}
	current, err := runs.Fingerprint(live.stack, live.cfg, live.sourceID)
	if err != nil || current != fingerprint || live.endpoint.URL != t.endpoint.URL {
		runs.Record(h.DataStore, s, event, "blocked", "Stack changed during checkout")
		return httperror.Conflict("Stack changed during checkout. Review again.", nil)
	}
	if candidate.Expires <= time.Now().Unix() || candidate.PromotionRun != promotionRun(preview) {
		runs.Record(h.DataStore, s, event, "blocked", "Review expired or staging deployment changed")
		return httperror.Conflict("Review expired or staging changed. Check changes again.", nil)
	}
	if req.Action == "endorse" {
		candidate.EndorserID, candidate.EndorsedBy = t.user.UserID, event.Actor
		event.Status, event.Reason = "endorsed", "Waiting for a second administrator"
		if err := runs.Update(h.DataStore, s, func(j *runs.Journal) error { j.Pending = candidate; j.Put(event); return nil }); err != nil {
			return httperror.InternalServerError("Cannot save first approval", err)
		}
		return response.Empty(w)
	}
	if t.dual() && !h.validEndorser(live, candidate) {
		runs.Record(h.DataStore, s, event, "blocked", "First approval no longer authorized")
		return httperror.Conflict("First approval no longer authorized. Review again.", nil)
	}
	return h.deployReviewed(w, live, event, dir, preview.Services)
}
