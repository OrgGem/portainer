package stacks

import (
	"net/http"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/gitops/runs"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/deployments"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
)

type deploymentSettings struct {
	Mode                 string
	LegacyMode           bool
	Revision             int
	IdentityID           portainer.UserID `json:",omitempty"`
	IdentityName         string           `json:",omitempty"`
	IdentityValid        bool
	IdentityOptions      []deployments.IdentityOption `json:",omitempty"`
	PollingInterval      string
	WebhookEnabled       bool
	AutomationRestricted bool
}

func (h *Handler) deploymentSettings(t *reviewTarget, admin bool) (deploymentSettings, error) {
	s := t.stack
	settings := deploymentSettings{
		Mode:            runs.EffectiveMode(s, t.scheduled),
		LegacyMode:      s.DeploymentMode == "",
		Revision:        s.DeploymentRevision,
		PollingInterval: t.interval,
		WebhookEnabled:  s.AutoUpdate != nil && s.AutoUpdate.Webhook != "",
	}
	if !admin {
		return settings, nil
	}
	restricted, err := security.EndpointHasUnattendedRestrictions(h.DataStore, s.EndpointID)
	if err != nil {
		return settings, err
	}
	settings.AutomationRestricted = restricted
	err = h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		if id := s.DeploymentIdentity; id != nil {
			settings.IdentityID = id.UserID
			if u, err := deployments.ResolveDeploymentIdentity(tx, s); err == nil {
				settings.IdentityValid, settings.IdentityName = true, u.Username
			}
		}
		var err error
		settings.IdentityOptions, err = deployments.DeploymentIdentityOptions(tx, s)
		return err
	})
	return settings, err
}

// stackAccess holds the same per-stack lock as polling and webhook execution.
// Never let an old approval-only client turn off a saved explicit mode.
func (h *Handler) setDeploymentMode(r *http.Request, t *reviewTarget, req *reviewRequest) *httperror.HandlerError {
	s := t.stack
	if req.Mode == "" {
		if s.DeploymentMode != "" || req.Revision != nil || req.IdentityID != 0 {
			return httperror.Conflict("Reload the deployment settings and select a mode", nil)
		}
		return nil
	}
	if req.Revision == nil || *req.Revision != s.DeploymentRevision {
		return httperror.Conflict("Deployment settings changed. Reload before saving.", nil)
	}
	approval := req.Mode == runs.Approval
	if req.Enabled != nil && *req.Enabled != approval {
		return httperror.BadRequest("Approval must match the selected deployment mode", nil)
	}
	req.Enabled = &approval
	switch req.Mode {
	case runs.Manual, runs.Approval:
		if req.IdentityID != 0 {
			return httperror.BadRequest("Only automatic deployments use a deployment identity", nil)
		}
		s.DeploymentIdentity = nil
	case runs.Automatic:
		if req.IdentityID <= 0 {
			return httperror.BadRequest("Select a deployment identity", nil)
		}
		var identity *portainer.DeploymentIdentity
		err := h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
			var err error
			identity, err = deployments.BindDeploymentIdentity(tx, s, req.IdentityID)
			return err
		})
		if err != nil {
			return httperror.Forbidden("The deployment identity needs permission to deploy this stack and access its Git source", nil)
		}
		host, err := h.standaloneHost(r.Context(), t.endpoint)
		if err != nil || host != identity.DaemonID {
			return httperror.Conflict("Cannot verify the Docker Standalone host. Refresh the environment snapshot and retry.", nil)
		}
		s.DeploymentIdentity = identity
	default:
		return httperror.BadRequest("Unknown deployment mode", nil)
	}
	s.DeploymentMode = req.Mode
	return nil
}
