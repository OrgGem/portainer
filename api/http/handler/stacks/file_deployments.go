package stacks

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/deployments"
	"github.com/portainer/portainer/api/stacks/stackutils"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

type fileDeploymentPage struct {
	deploymentPage
	Status      portainer.StackStatus
	Version     string
	CanRedeploy bool
}

// A confirmation belongs to one environment and one saved deployment. This
// also prevents a delayed second click from recreating containers again.
func fileDeploymentVersion(s *portainer.Stack, ep *portainer.Endpoint, j runs.Journal) string {
	var attempt string
	if j.LastAttempt != nil {
		attempt = j.LastAttempt.ID
	}
	var configVersion int
	if s.Configuration != nil {
		configVersion = s.Configuration.Version
	}
	version := fmt.Sprintf("%d/%d/%d/%d/%d/%s/%d/%s", s.EndpointID, s.ID, s.CreationDate, s.UpdateDate, configVersion, attempt, ep.Type, ep.URL)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(version)))
}

func (h *Handler) fileDeployments(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	s, ep, control, user, e := h.loadFileStack(r, false)
	if e != nil {
		return e
	}
	j, err := runs.Read(h.DataStore, s)
	if err != nil {
		return httperror.InternalServerError("Cannot read deployment history", err)
	}
	permissions, err := h.stackPermissions(user, s, control)
	canDeploy := err == nil && slices.Contains(permissions, portainer.StackDeploy)
	canManage, err := h.userCanManageStacks(user, ep)
	return response.JSON(w, fileDeploymentPage{
		deploymentPage: h.historyPage(r, ep, s, user, j),
		Status:         s.Status,
		Version:        fileDeploymentVersion(s, ep, j),
		CanRedeploy:    err == nil && canManage && canDeploy && canRedeployFile(s, ep),
	})
}

func canRedeployFile(s *portainer.Stack, ep *portainer.Endpoint) bool {
	return standaloneDeploymentSupported(ep) && s.Status == portainer.StackStatusActive && !s.GitApprovalRequired &&
		(s.Configuration == nil || s.Configuration.PendingRevision == "")
}

// Redeploy the stored Compose definition without accepting a replacement file,
// variables, registry overrides, or a different target from the caller.
func (h *Handler) redeployFileStack(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	s, ep, _, user, e := h.loadControlledStack(r)
	if e != nil {
		return e
	}
	if id := r.URL.Query().Get("endpointId"); id != "" && id != fmt.Sprint(s.EndpointID) {
		return httperror.BadRequest("Environment ID must match the stack", nil)
	}
	var payload struct{ Version string }
	if err := decodeControlPayload(w, r, &payload, 1024); err != nil || payload.Version == "" {
		return httperror.BadRequest("A deployment version is required", nil)
	}
	j, err := runs.Read(h.DataStore, s)
	if err != nil {
		return httperror.InternalServerError("Cannot read deployment history", err)
	}
	if !canRedeployFile(s, ep) || payload.Version != fileDeploymentVersion(s, ep, j) {
		return httperror.Conflict("Refresh deployments and confirm the current active stack", nil)
	}
	host, err := h.standaloneHost(r.Context(), ep)
	if err != nil {
		return httperror.Conflict("Connect the environment to a Docker Standalone host before redeploying", nil)
	}
	var networkAccess *stackutils.NetworkAccess
	if err := h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		var err error
		networkAccess, err = deployments.LoadNetworkAccessTx(tx, ep.ID, user.User)
		return err
	}); err != nil {
		return httperror.InternalServerError("Unable to load network access information", err)
	}
	if err := deployments.ValidateStackForUser(r.Context(), s, ep, user.User, networkAccess, h.StackDeployer, h.FileService, security.ScopedEnvironmentAdmin(user, ep.ID)); err != nil {
		return httperror.Forbidden("Stack files are not allowed for this user", nil)
	}
	config, err := deployments.CreateComposeStackDeploymentConfigTx(h.DataStore, user, s, ep, h.FileService, h.StackDeployer, false, false, true)
	if err != nil {
		return httperror.InternalServerError("Cannot prepare deployment", nil)
	}
	s.UpdatedBy, s.UpdateDate = user.User.Username, time.Now().Unix()
	stackutils.PrepareStackStatusForDeployment(s)
	if err := h.DataStore.Stack().Update(s.ID, s); err != nil {
		return httperror.InternalServerError("Cannot mark deployment in progress", err)
	}
	runs.StackTarget(r.Context(), s)
	event := h.queueFileDeployment(r.Context(), s, verifiedRedeployment{config, func(ctx context.Context) error {
		if current, err := h.standaloneHost(ctx, ep); err != nil || current != host {
			return errors.New("Docker host changed or became unavailable. Check running services")
		}
		return nil
	}}, nil, "redeploy")
	return response.JSONWithStatus(w, event, http.StatusAccepted)
}

type verifiedRedeployment struct {
	*deployments.ComposeStackDeploymentConfig
	verify func(context.Context) error
}

func (v verifiedRedeployment) Deploy(ctx context.Context) error {
	if err := v.ComposeStackDeploymentConfig.Deploy(ctx); err != nil {
		return err
	}
	return v.verify(ctx)
}

func (h *Handler) queueFileDeployment(ctx context.Context, stack *portainer.Stack, config deployments.StackDeploymentConfiger, postDeploy postDeployFunc, trigger string) runs.Event {
	s := *stack
	event := runs.NewOperation(ctx, trigger, s.UpdatedBy)
	trace.Enrich(ctx, func(e *audit.Event) { e.Result = "accepted"; e.RunID = event.ID })
	if trigger == "redeploy" {
		trace.Handled(ctx)
	}
	runs.Record(h.DataStore, &s, event, "running", "Applying Compose configuration")
	deployUnlock, ok := h.tryLockStackDeploy(s.ID)
	go func() {
		if !ok {
			mu := h.deployLock(s.ID)
			mu.Lock()
			deployUnlock = mu.Unlock
		}
		err := stackDeployContext(event.DeploymentContext(context.Background(), &s), h.DataStore, s.ID, config, postDeploy)
		unlock := runs.Lock(s.ID)
		if err != nil {
			runs.Record(h.DataStore, &s, event, "failed", "Deployment failed. Check running services.")
		} else {
			runs.Record(h.DataStore, &s, event, "success", "Compose deployment completed")
		}
		deployUnlock()
		unlock()
	}()
	return event
}
