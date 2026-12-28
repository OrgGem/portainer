package containers

import (
	"errors"
	"net/http"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	dockerproxy "github.com/portainer/portainer/api/http/proxy/factory/docker"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/logs"
	"github.com/portainer/portainer/api/uac"
	roleauth "github.com/portainer/portainer/pkg/authorization"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"

	cerrdefs "github.com/containerd/errdefs"
	dockercontainer "github.com/docker/docker/api/types/container"
)

// inspectAuthorizedContainer resolves the container reference (full ID, short ID or name) and checks
// its resource control. It returns the inspected container so the caller acts on the one authorized.
// proxyAction names the Docker proxy operation which the request stands in for, if there is one.
func (handler *Handler) inspectAuthorizedContainer(r *http.Request, endpoint *portainer.Endpoint, containerRef string, agentTargetHeader string, proxyAction string, deniedMessage string) (dockercontainer.InspectResponse, *httperror.HandlerError) {
	securityContext, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil {
		return dockercontainer.InspectResponse{}, httperror.InternalServerError("Unable to retrieve user details from request context", err)
	}

	cli, err := handler.dockerClientFactory.CreateClient(endpoint, agentTargetHeader, nil)
	if err != nil {
		return dockercontainer.InspectResponse{}, httperror.InternalServerError("Unable to connect to the Docker daemon", err)
	}
	defer logs.CloseAndLogErr(cli)

	inspect, err := cli.ContainerInspect(r.Context(), containerRef)
	if cerrdefs.IsNotFound(err) {
		return dockercontainer.InspectResponse{}, httperror.NotFound("Unable to find the container", err)
	} else if err != nil {
		return dockercontainer.InspectResponse{}, httperror.InternalServerError("Unable to inspect the container", err)
	}

	// Custom roles must see the same containers here as through the Docker proxy.
	if access := securityContext.Access; proxyAction != "" && !securityContext.IsAdmin && access != nil && access.Domain != nil {
		allowed, err := dockerproxy.AllowsContainer(r.Context(), handler.dataStore, access, cli, proxyAction, inspect)
		if err != nil {
			return dockercontainer.InspectResponse{}, httperror.InternalServerError("Unable to verify access to the container", err)
		}
		if !allowed {
			return dockercontainer.InspectResponse{}, httperror.Forbidden(deniedMessage, security.ErrStandaloneRoleDenied)
		}
		return inspect, nil
	}

	if !securityContext.IsAdmin && (r.Method != http.MethodGet || securityContext.Access != nil && securityContext.Access.Domain != nil) {
		if denied := handler.checkInfrastructureAccess(endpoint.ID, inspect); denied != nil {
			return dockercontainer.InspectResponse{}, denied
		}
	}

	var labels map[string]string
	if inspect.Config != nil {
		labels = inspect.Config.Labels
	}

	if err := handler.dataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		if !securityContext.IsAdmin {
			access, err := roleauth.StandaloneAccessForUser(tx, securityContext.UserID, endpoint)
			if err != nil {
				return err
			}
			if access != nil && access.Domain != nil {
				scope, err := security.NewWorkloadScope(tx, access)
				if err != nil || r.Method != http.MethodGet || !access.Allows("containers.inspect", scope.Container(inspect.ID, labels)) {
					return httperror.Forbidden(deniedMessage, security.ErrStandaloneRoleDenied)
				}
				return nil
			}
			if access != nil && access.Explicit {
				if !roleauth.SupportsStandaloneRoles(endpoint) {
					return httperror.Forbidden(deniedMessage, security.ErrStandaloneRoleDenied)
				}
				control, err := uac.ContainerResourceControlGetter(tx, endpoint.ID)(dockercontainer.Summary{ID: inspect.ID, Labels: labels})
				if err != nil {
					return err
				}
				teamIDs := make([]portainer.TeamID, 0, len(securityContext.UserMemberships))
				for _, m := range securityContext.UserMemberships {
					teamIDs = append(teamIDs, m.TeamID)
				}
				if !roleauth.StandaloneResourceAccess(access, securityContext.UserID, teamIDs, control) {
					return httperror.Forbidden(deniedMessage, errors.New("user is not authorized to access this container"))
				}
				return nil
			}
		}

		allowed, err := containerAccessAllowed(tx, endpoint.ID, securityContext, inspect.ID, labels)
		if err != nil {
			return err
		}

		if !allowed {
			return httperror.Forbidden(deniedMessage, errors.New("user is not authorized to access this container"))
		}

		return nil
	}); err != nil {
		return dockercontainer.InspectResponse{}, response.TxErrorResponse(err)
	}

	return inspect, nil
}

func containerAccessAllowed(tx dataservices.DataStoreTx, endpointID portainer.EndpointID, securityContext *security.RestrictedRequestContext, containerID string, labels map[string]string) (bool, error) {
	target := []dockercontainer.Summary{{ID: containerID, Labels: labels}}

	allowed, err := uac.FilterByResourceControl(target, securityContext.User, securityContext.UserMemberships, uac.ContainerResourceControlGetter(tx, endpointID))
	if err != nil {
		return false, err
	}

	return len(allowed) > 0, nil
}
