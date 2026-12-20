package endpoints

import (
	"net/http"
	"strings"
	"time"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/portainer/portainer/api/traffic"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/request"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

// Keep the data contract separate from Stack, traffic.State and logexport.Config.
// Those records contain deployment parameters and private operator settings.
type topologyStack struct {
	ID           portainer.StackID
	CreationDate int64
	Name         string
	Status       portainer.StackStatus
}

type topologyResponse struct {
	EndpointID  portainer.EndpointID
	SampledAt   int64
	Unavailable []string
	Stacks      *[]topologyStack    `json:",omitempty"`
	History     *[]traffic.Topology `json:",omitempty"`
	Traffic     *traffic.Topology   `json:",omitempty"`
	Logs        *logexport.Topology `json:",omitempty"`
}

func (h *Handler) topologyEndpoint(r *http.Request) (*portainer.Endpoint, *httperror.HandlerError) {
	ctx, err := security.RetrieveRestrictedRequestContext(r)
	// Check the freshly loaded account too in case a token predates a demotion.
	if err != nil || !ctx.IsAdmin || ctx.User == nil || ctx.User.Role != portainer.AdministratorRole {
		return nil, httperror.Forbidden("Administrator required", nil)
	}
	id, err := request.RetrieveNumericRouteVariableValue(r, "id")
	if err != nil || id <= 0 {
		return nil, httperror.BadRequest("Invalid environment", nil)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(portainer.EndpointID(id))
	if err != nil || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return nil, httperror.Forbidden("Environment unavailable", nil)
	}
	if (ep.Type != portainer.DockerEnvironment && ep.Type != portainer.AgentOnDockerEnvironment) || ep.ContainerEngine == portainer.ContainerEnginePodman {
		return nil, httperror.BadRequest("Select a Docker or Docker Agent environment", nil)
	}
	return ep, nil
}

// @id EndpointTopology
// @summary Read stored Compose, HAProxy and log mapping metadata
// @description Administrator only. Returns configuration as of SampledAt (Unix seconds), not live gateway or collector health. Failed layers are omitted and listed in Unavailable.
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param id path int true "Environment ID"
// @param layers query string false "Comma-separated subset of stacks,traffic,logs,history. Defaults to stacks,traffic,logs."
// @success 200 {object} topologyResponse
// @failure 400 "Invalid environment or layer"
// @failure 403 "Access denied"
// @router /endpoints/{id}/topology [get]
func (h *Handler) endpointTopology(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	ep, accessErr := h.topologyEndpoint(r)
	if accessErr != nil {
		return accessErr
	}

	layers := []string{"stacks", "traffic", "logs"}
	if values, ok := r.URL.Query()["layers"]; ok {
		if len(values) != 1 {
			return httperror.BadRequest("Specify layers once", nil)
		}
		layers = strings.Split(values[0], ",")
	}
	want := make(map[string]bool, 4)
	for _, layer := range layers {
		if want[layer] || (layer != "stacks" && layer != "traffic" && layer != "logs" && layer != "history") {
			return httperror.BadRequest("Invalid topology layers", nil)
		}
		want[layer] = true
	}

	view := topologyResponse{EndpointID: ep.ID, SampledAt: time.Now().Unix(), Unavailable: []string{}}
	if want["stacks"] {
		// The same global administrators as StackList can see all resource
		// controls. Never include stacks from other environments or orphans.
		stacks, err := h.DataStore.Stack().ReadAll(func(s portainer.Stack) bool {
			return s.EndpointID == ep.ID && s.Type == portainer.DockerComposeStack
		})
		if err != nil {
			view.Unavailable = append(view.Unavailable, "stacks")
		} else {
			rows := make([]topologyStack, len(stacks))
			for i, stack := range stacks {
				rows[i] = topologyStack{ID: stack.ID, Name: stack.Name, CreationDate: stack.CreationDate, Status: stack.Status}
			}
			view.Stacks = &rows
		}
	}

	// Match the feature gates used for the gateway and collector. Do not
	// acquire a Docker client or trigger reconciliation, even when offline.
	supported := ep.Type == portainer.AgentOnDockerEnvironment || strings.HasPrefix(ep.URL, "unix://")
	if want["history"] {
		if supported {
			if rows, err := traffic.ReadTopologyHistory(h.DataStore.Connection(), ep.ID); err == nil {
				view.History = &rows
				if want["traffic"] && len(rows) > 0 {
					view.Traffic = &rows[0]
				}
			}
		}
		if view.History == nil {
			view.Unavailable = append(view.Unavailable, "history")
		}
	}
	// A malformed old revision must not hide a valid current configuration.
	if want["traffic"] && view.Traffic == nil {
		if supported {
			if snapshot, err := traffic.ReadTopology(h.DataStore.Connection(), ep.ID); err == nil {
				view.Traffic = &snapshot
			}
		}
		if view.Traffic == nil {
			view.Unavailable = append(view.Unavailable, "traffic")
		}
	}
	if want["logs"] {
		if supported {
			if snapshot, err := h.LogTargets.ReadTopology(h.DataStore.Connection(), ep); err == nil {
				view.Logs = &snapshot
			}
		}
		if view.Logs == nil {
			view.Unavailable = append(view.Unavailable, "logs")
		}
	}
	return response.JSON(w, view)
}
