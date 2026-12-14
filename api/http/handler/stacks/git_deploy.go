package stacks

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/gitops/workflows"
	"github.com/portainer/portainer/api/stacks/deployments"
	"github.com/portainer/portainer/api/stacks/stackutils"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

// The stack mutation lock is held until both the checkout and the database
// have been finalized. Restoring the checkout does not roll back containers.
func (h *Handler) deployReviewed(w http.ResponseWriter, t *reviewTarget, event runs.Event, dir string, services []runs.ServiceChange) *httperror.HandlerError {
	s := t.stack
	config, err := deployments.CreateComposeStackDeploymentConfigTx(h.DataStore, t.user, s, t.endpoint, h.FileService, h.StackDeployer, s.Option != nil && s.Option.Prune, true, false)
	if err != nil {
		runs.Record(h.DataStore, s, event, "failed", "Deployment preparation failed")
		return httperror.InternalServerError("Cannot prepare deployment", nil)
	}
	stackutils.PrepareStackStatusForDeployment(s)
	if err = h.DataStore.Stack().Update(s.ID, s); err != nil {
		return httperror.InternalServerError("Cannot mark deployment in progress", err)
	}
	runs.Record(h.DataStore, s, event, "running", "Applying approved checkout")
	projectPath := filepath.Clean(s.ProjectPath)
	backup := projectPath + ".previous-" + event.ID
	moved := false
	installed := false
	reason := "Unable to install approved checkout"
	if err = os.Rename(projectPath, backup); err == nil {
		moved = true
		if err = os.Rename(dir, projectPath); err == nil {
			installed = true
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			reason = "Compose deployment failed. Check running services before retrying."
			if err = config.Deploy(ctx); err == nil {
				reason, err = h.waitReviewed(ctx, t, services)
			}
		}
	}
	if err != nil {
		if moved {
			if installed {
				err = os.Rename(projectPath, dir)
			} else {
				err = nil
			}
			if err != nil || os.Rename(backup, projectPath) != nil {
				reason = "Checkout recovery required. Inspect the previous directory before retrying."
			}
		}
		stackutils.UpdateStackStatusFromDeploymentResult(s, errors.New(reason))
		runs.Record(h.DataStore, s, event, "failed", reason)
		if err := h.DataStore.Stack().Update(s.ID, s); err != nil {
			return httperror.InternalServerError("Unable to persist deployment failure", err)
		}
		return httperror.InternalServerError(reason, nil)
	}
	previous := *s
	stackutils.UpdateStackStatusFromDeploymentResult(s, nil)
	s.UpdatedBy = event.Actor
	s.UpdateDate = time.Now().Unix()
	s.CurrentDeploymentInfo = &portainer.StackDeploymentInfo{
		SourceID: t.sourceID, RepositoryURL: t.cfg.URL, ConfigFilePath: s.EntryPoint,
		ReferenceName: t.cfg.ReferenceName, ConfigHash: event.Commit, AdditionalFiles: s.AdditionalFiles,
	}
	if err = h.DataStore.UpdateTx(func(tx dataservices.DataStoreTx) error {
		if err := workflows.UpdateArtifactFileForStack(tx, s.WorkflowID, s.ID, t.sourceID, func(a *portainer.ArtifactFile) {
			a.Hash = event.Commit
			a.RefStatus, a.PathStatus = portainer.SourceStatusHealthy, portainer.SourceStatusHealthy
			a.PathError, a.RefError = "", ""
		}); err != nil {
			return err
		}
		return tx.Stack().Update(s.ID, s)
	}); err != nil {
		reason = "Services changed but persistence failed. Check running state."
		stackutils.UpdateStackStatusFromDeploymentResult(&previous, errors.New(reason))
		if saveErr := h.DataStore.Stack().Update(previous.ID, &previous); saveErr != nil {
			err = errors.Join(err, saveErr)
		}
		runs.Record(h.DataStore, s, event, "failed", reason)
		return httperror.InternalServerError("Unable to record deployment. Check running state.", err)
	}
	if err = os.RemoveAll(backup); err != nil {
		reason += " Previous checkout retained."
	}
	runs.Record(h.DataStore, s, event, "success", reason)
	return response.Empty(w)
}

func (h *Handler) waitReviewed(ctx context.Context, t *reviewTarget, services []runs.ServiceChange) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	client, err := h.DockerClientFactory.CreateClient(t.endpoint, "", nil)
	if err != nil {
		return "Unable to connect to Docker to verify the deployment", err
	}
	defer func() { _ = client.Close() }()
	project := t.stack.Name
	if h.ComposeStackManager != nil {
		project = h.ComposeStackManager.NormalizeStackName(t.stack.Name)
	}
	query := container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project="+project), filters.Arg("label", "com.docker.compose.oneoff=False"))}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		list, err := client.ContainerList(ctx, query)
		if err != nil {
			return "Unable to verify running services", err
		}
		ready, unchecked := true, false
		for _, svc := range services {
			found := false
			for _, c := range list {
				if c.Labels["com.docker.compose.service"] != svc.Name {
					continue
				}
				found = true
				if svc.Action == "removed" {
					if t.stack.Option != nil && t.stack.Option.Prune {
						ready = false
					}
					continue
				}
				detail, err := client.ContainerInspect(ctx, c.ID)
				if err != nil || detail.State == nil || !detail.State.Running || detail.State.Restarting || detail.State.Paused || detail.Config == nil || detail.Config.Image != svc.After {
					ready = false
					continue
				}
				if detail.State.Health == nil {
					unchecked = true
				} else if detail.State.Health.Status != "healthy" {
					ready = false
				}
			}
			if !found && svc.Action != "removed" {
				ready = false
			}
		}
		if ready {
			if unchecked {
				return "Running. Some services have no health check.", nil
			}
			return "All services healthy", nil
		}
		select {
		case <-ctx.Done():
			return "Service readiness timed out. Check running services before retrying.", ctx.Err()
		case <-tick.C:
		}
	}
}
