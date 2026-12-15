package docker

import (
	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	dockertypes "github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/http/proxy/factory/utils"
	"github.com/portainer/portainer/api/http/security"
	"net/http"
	"strings"
)

// Called after normal resource authorization, for non-global-admin callers.
// Internal Compose clients use their own authenticated connection, not this proxy.
func (t *Transport) executeRestrictedContainerRequest(r *http.Request, id string, kind portainer.ResourceControlType) (*http.Response, error) {
	unsafe := (r.Method != http.MethodGet && r.Method != http.MethodHead) || r.Header.Get("Upgrade") != "" ||
		strings.Contains(r.URL.Path, "/attach") || strings.Contains(r.URL.Path, "/archive") || strings.Contains(r.URL.Path, "/export")
	if kind == portainer.VolumeResourceControl && (unsafe || strings.Contains(r.URL.Path, "/v2/browse/")) && dockertypes.IsManagedLogCollectorVolume(id) {
		return utils.WriteAccessDeniedResponse()
	}
	if kind == portainer.ContainerResourceControl && unsafe {
		cli, err := t.dockerClientFactory.CreateClient(t.endpoint, r.Header.Get(portainer.PortainerAgentTargetHeader), nil)
		if err != nil {
			return nil, err
		}
		defer cli.Close()
		item, err := cli.ContainerInspect(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if dockertypes.IsManagedInfrastructureContainer(item) {
			return utils.WriteAccessDeniedResponse()
		}
	}
	return t.executeDockerRequest(r)
}

// pruneContainersOperation prevents scoped environment admins from pruning
// stopped managed infrastructure containers (such as paused Vector collectors,
// daily log sync workers, or traffic gateways).
func (t *Transport) pruneContainersOperation(r *http.Request) (*http.Response, error) {
	tokenData, err := security.RetrieveTokenData(r)
	if err != nil {
		return nil, err
	}
	if tokenData.Role == portainer.AdministratorRole {
		return t.executeDockerRequest(r)
	}
	access, err := t.standaloneAccess(r)
	if err != nil {
		return nil, err
	}
	if !access.EnvironmentAdmin() {
		return utils.WriteAccessDeniedResponse()
	}
	cli, err := t.dockerClientFactory.CreateClient(t.endpoint, r.Header.Get(portainer.PortainerAgentTargetHeader), nil)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	list, err := cli.ContainerList(r.Context(), container.ListOptions{All: true})
	if err != nil {
		return nil, err
	}
	for _, item := range list {
		if item.State == "running" || item.State == "restarting" {
			continue
		}
		if dockertypes.IsManagedInfrastructureSummary(item) {
			return utils.WriteAccessDeniedResponse()
		}
	}
	return t.executeDockerRequest(r)
}
