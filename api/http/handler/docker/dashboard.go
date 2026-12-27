package docker

import (
	"errors"
	"net/http"
	"slices"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/api/types/volume"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/docker/stats"
	"github.com/portainer/portainer/api/http/handler/docker/utils"
	"github.com/portainer/portainer/api/http/middlewares"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/uac"
	"github.com/portainer/portainer/pkg/authorization"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
)

type imagesCounters struct {
	Total int   `json:"total"`
	Size  int64 `json:"size"`
}

type dashboardResponse struct {
	Containers stats.ContainerStats `json:"containers"`
	Services   int                  `json:"services"`
	Images     imagesCounters       `json:"images"`
	Volumes    int                  `json:"volumes"`
	Networks   int                  `json:"networks"`
	Stacks     int                  `json:"stacks"`
}

// @id dockerDashboard
// @summary Get counters for the dashboard
// @description **Access policy**: restricted
// @tags docker
// @security jwt
// @param environmentId path int true "Environment identifier"
// @accept json
// @produce json
// @success 200 {object} dashboardResponse "Success"
// @failure 400 "Bad request"
// @failure 500 "Internal server error"
// @router /docker/{environmentId}/dashboard [get]
func (h *Handler) dashboard(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	var resp dashboardResponse
	err := h.dataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		cli, httpErr := utils.GetClient(r, h.dockerClientFactory)
		if httpErr != nil {
			return httpErr
		}

		context, err := security.RetrieveRestrictedRequestContext(r)
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve user details from request context", err)
		}
		user, err := tx.User().Read(context.UserID)
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve user", err)
		}

		endpoint, err := middlewares.FetchEndpoint(r)
		if err != nil {
			return err
		}

		access, err := authorization.StandaloneAccessForUser(tx, user.ID, endpoint)
		if err != nil {
			return err
		}
		containers, err := cli.ContainerList(r.Context(), container.ListOptions{All: true})
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve Docker containers", err)
		}

		scoped := !context.IsAdmin && access != nil && access.Domain != nil
		if scoped {
			scope, err := security.NewWorkloadScope(tx, access)
			if err != nil {
				return httperror.Forbidden("Unable to resolve the workload scope", err)
			}
			containers = slices.DeleteFunc(containers, func(c container.Summary) bool {
				return docker.IsManagedInfrastructureSummary(c) || !access.Allows("containers.view", scope.Container(c.ID, c.Labels))
			})
		} else if containers, err = uac.FilterByResourceControl(containers, user, context.UserMemberships, uac.ContainerResourceControlGetter(tx, endpoint.ID), access); err != nil {
			return err
		}

		images, err := cli.ImageList(r.Context(), image.ListOptions{})
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve Docker images", err)
		}

		if scoped {
			images = slices.DeleteFunc(images, func(i image.Summary) bool {
				return !access.Allows("images.view", portainer.AccessResource{Kind: "image", ID: i.ID})
			})
		}
		var totalSize int64
		for _, image := range images {
			totalSize += image.Size
		}

		info, err := cli.Info(r.Context())
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve Docker info", err)
		}

		if scoped && (info.ID == "" || info.ID != access.Domain.DaemonID || info.Swarm.NodeID != "") {
			return httperror.Forbidden("Docker host identity changed", nil)
		}
		isSwarmManager := info.Swarm.ControlAvailable && info.Swarm.NodeID != ""

		var services []swarm.Service
		if isSwarmManager {
			servicesRes, err := cli.ServiceList(r.Context(), types.ServiceListOptions{})
			if err != nil {
				return httperror.InternalServerError("Unable to retrieve Docker services", err)
			}

			if services, err = uac.FilterByResourceControl(servicesRes, user, context.UserMemberships, uac.ServiceResourceControlGetter(tx, endpoint.ID), access); err != nil {
				return err
			}
		}

		volumesRes, err := cli.VolumeList(r.Context(), volume.ListOptions{})
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve Docker volumes", err)
		}

		// Volume ResourceControls are keyed by "<name>_<dockerID>" (see Transport.getVolumeResourceID),
		// so volumes must be looked up the same way the proxy would.
		dockerID := docker.EngineID(info)

		var volumes []*volume.Volume
		if scoped {
			volumes = slices.DeleteFunc(volumesRes.Volumes, func(v *volume.Volume) bool {
				return v == nil || docker.IsManagedLogCollectorVolume(v.Name) || !access.Allows("volumes.view", portainer.AccessResource{Kind: "volume", ID: v.Name})
			})
		} else if volumes, err = uac.FilterByResourceControl(volumesRes.Volumes, user, context.UserMemberships, func(item *volume.Volume) (*portainer.ResourceControl, error) {
			if item == nil {
				return nil, errors.New("Found nil volume in volumes list")
			}
			return uac.VolumeResourceControlGetter(tx, endpoint.ID, dockerID)(*item)
		}, access); err != nil {
			return err
		}

		networks, err := cli.NetworkList(r.Context(), network.ListOptions{})
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve Docker networks", err)
		}

		if scoped {
			networks = slices.DeleteFunc(networks, func(n network.Summary) bool {
				return !access.Allows("networks.view", portainer.AccessResource{Kind: "network", ID: n.ID})
			})
		} else if networks, err = uac.FilterByResourceControl(networks, user, context.UserMemberships, uac.NetworkResourceControlGetter(tx, endpoint.ID), access); err != nil {
			return err
		}

		environment, err := middlewares.FetchEndpoint(r)
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve environment", err)
		}

		stackCount := 0
		if scoped {
			stacks, err := tx.Stack().ReadAll()
			if err != nil {
				return err
			}
			for i := range stacks {
				if stacks[i].EndpointID == environment.ID && stacks[i].Type == portainer.DockerComposeStack && access.Allows("stacks.view", security.StackTarget(&stacks[i])) {
					stackCount++
				}
			}
		} else if environment.SecuritySettings.AllowStackManagementForRegularUsers || context.IsAdmin || access.EnvironmentAdmin() {
			stacks, err := utils.GetDockerStacks(tx, context, environment.ID, containers, services)
			if err != nil {
				return httperror.InternalServerError("Unable to retrieve stacks", err)
			}

			stackCount = len(stacks)
		}

		containersStats, err := stats.CalculateContainerStats(r.Context(), cli, info.Swarm.ControlAvailable, containers)
		if err != nil {
			return httperror.InternalServerError("Unable to retrieve Docker containers stats", err)
		}

		resp = dashboardResponse{
			Images: imagesCounters{
				Total: len(images),
				Size:  totalSize,
			},
			Services:   len(services),
			Containers: containersStats,
			Networks:   len(networks),
			Volumes:    len(volumes),
			Stacks:     stackCount,
		}

		return nil
	})

	return response.TxResponse(w, resp, err)
}
