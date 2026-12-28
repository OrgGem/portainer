package stacks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/portainer/portainer/api/audit"
	"github.com/portainer/portainer/api/audit/trace"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/deployments"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

// @id WebhookInvoke
// @summary Webhook for triggering stack updates from git
// @description **Access policy**: public
// @tags stacks
// @param webhookID path string true "Stack identifier"
// @success 200 "Success"
// @failure 400 "Invalid request"
// @failure 403 "Environment policy prevents unattended deployment"
// @failure 409 "Autoupdate for the stack isn't available" or "Stack deployment is already in progress"
// @failure 500 "Server error"
// @router /stacks/webhooks/{webhookID} [post]
func (handler *Handler) webhookInvoke(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	webhookID, err := retrieveUUIDRouteVariableValue(r, "webhookID")
	if err != nil {
		return httperror.BadRequest("Invalid webhook identifier route variable", err)
	}

	stack, err := handler.DataStore.Stack().StackByWebhookID(webhookID.String())
	if err != nil {
		statusCode := http.StatusInternalServerError
		if handler.DataStore.IsErrObjectNotFound(err) {
			statusCode = http.StatusNotFound
		}

		return httperror.NewError(statusCode, "Unable to find the stack by webhook ID", err)
	}

	runs.StackTarget(r.Context(), stack)
	trace.Enrich(r.Context(), func(e *audit.Event) { e.Actor = audit.Actor{Type: "webhook", Name: "Webhook"} })
	push, err := readGitPush(r)
	if err != nil {
		return httperror.BadRequest("Cannot read webhook payload", err)
	}
	push.WebhookID = webhookID.String()
	if err = deployments.RedeployFromWebhook(trace.WithOperation(context.Background(), trace.Snapshot(r.Context())), stack.ID, handler.StackDeployer, handler.DataStore, handler.GitService, handler.FileService, push); err != nil {
		var StackAuthorMissingErr *deployments.StackAuthorMissingErr
		if errors.Is(err, security.ErrStackDockerAccessDenied) {
			if stack.DeploymentMode == runs.Automatic {
				return httperror.Conflict("Automatic deployment is unavailable. Check the deployment identity.", nil)
			}
			return httperror.Forbidden("Environment policy prevents unattended deployment", nil)
		}
		if errors.As(err, &StackAuthorMissingErr) {
			return httperror.Conflict("Autoupdate for the stack isn't available", nil)
		}

		return httperror.InternalServerError("Failed to update the stack", err)
	}

	return response.Empty(w)
}

func retrieveUUIDRouteVariableValue(r *http.Request, name string) (uuid.UUID, error) {
	webhookID, err := request.RetrieveRouteVariableValue(r, name)
	if err != nil {
		return uuid.Nil, err
	}

	uid, err := uuid.Parse(webhookID)
	if err != nil {
		return uuid.Nil, err
	}

	return uid, nil
}

// Legacy callers can send an empty body, arbitrary text or a tag event.
// Only a recognized JSON ref can suppress a refresh. Bound the amount read
// from large pushes and fall back to checking the configured source.
func readGitPush(r *http.Request) (deployments.GitPush, error) {
	var push deployments.GitPush
	for _, key := range []string{"X-GitHub-Delivery", "X-Gitlab-Event-UUID", "X-Gitlab-Webhook-UUID"} {
		if id := strings.TrimSpace(r.Header.Get(key)); id != "" && len(id) <= 128 {
			push.DeliveryID = key + ":" + id
			break
		}
	}
	const limit = 1 << 20
	if r.Body == nil || r.ContentLength > limit {
		return push, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return push, err
	}
	var event struct {
		Ref string `json:"ref"`
	}
	if len(body) <= limit && json.Unmarshal(body, &event) == nil && len(event.Ref) <= 1024 && !strings.ContainsAny(event.Ref, " \r\n\t") {
		push.Ref = event.Ref
	}
	return push, nil
}
