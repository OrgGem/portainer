package docker

import (
	"context"
	"net/http"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	dockerclient "github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	dockertypes "github.com/portainer/portainer/api/docker"
	"github.com/portainer/portainer/api/http/proxy/factory/utils"
	"github.com/portainer/portainer/api/http/security"
)

func (t *Transport) readExternalCollector() (security.ExternalCollectorResources, error) {
	if t.dataStore == nil || t.endpoint == nil {
		return security.ExternalCollectorResources{}, nil
	}
	return security.ReadExternalCollectorResources(t.dataStore.Connection(), t.endpoint.ID)
}

func (t *Transport) isProtectedContainerInspect(item container.InspectResponse) (bool, error) {
	ext, err := t.readExternalCollector()
	if err != nil {
		return false, err
	}
	return item.ContainerJSONBase == nil || dockertypes.IsManagedInfrastructureContainer(item) || ext.ProtectsContainer(item.ID, item.Mounts), nil
}

func (t *Transport) isProtectedContainer(ctx context.Context, cli *dockerclient.Client, ref string) (bool, error) {
	item, err := cli.ContainerInspect(ctx, ref)
	if err != nil {
		return false, err
	}
	return t.isProtectedContainerInspect(item)
}

func (t *Transport) isProtectedVolume(ctx context.Context, cli *dockerclient.Client, name string) (bool, error) {
	ext, err := t.readExternalCollector()
	if err != nil {
		return false, err
	}
	if dockertypes.IsManagedLogCollectorVolume(name) || ext.ProtectsMount(name) {
		return true, nil
	}
	if !ext.HasCollector() || cli == nil {
		return false, nil
	}
	vol, err := cli.VolumeInspect(ctx, name)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return usesCollectorDevice(vol.Options, ext), nil
}

// Called after normal resource authorization, for non-global-admin callers.
// Internal Compose clients use their own authenticated connection, not this proxy.
func (t *Transport) executeRestrictedContainerRequest(r *http.Request, id string, kind portainer.ResourceControlType) (*http.Response, error) {
	unsafe := (r.Method != http.MethodGet && r.Method != http.MethodHead) || r.Header.Get("Upgrade") != "" ||
		strings.Contains(r.URL.Path, "/attach") || strings.Contains(r.URL.Path, "/archive") || strings.Contains(r.URL.Path, "/export")
	if kind == portainer.VolumeResourceControl && (unsafe || strings.Contains(r.URL.Path, "/browse/")) {
		ext, err := t.readExternalCollector()
		if err != nil {
			return nil, err
		}
		if dockertypes.IsManagedLogCollectorVolume(id) || ext.ProtectsMount(id) {
			return utils.WriteAccessDeniedResponse()
		}
		if ext.HasCollector() && t.endpoint != nil {
			cli, err := t.dockerClientFactory.CreateClient(t.endpoint, r.Header.Get(portainer.PortainerAgentTargetHeader), nil)
			if err != nil {
				return nil, err
			}
			defer cli.Close()
			protected, err := t.isProtectedVolume(r.Context(), cli, id)
			if err != nil {
				return nil, err
			}
			if protected {
				return utils.WriteAccessDeniedResponse()
			}
		}
	}
	if kind == portainer.ContainerResourceControl && unsafe {
		cli, err := t.dockerClientFactory.CreateClient(t.endpoint, r.Header.Get(portainer.PortainerAgentTargetHeader), nil)
		if err != nil {
			return nil, err
		}
		defer cli.Close()
		protected, err := t.isProtectedContainer(r.Context(), cli, id)
		if err != nil {
			return nil, err
		}
		if protected {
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
	ext, err := security.ReadExternalCollectorResources(t.dataStore.Connection(), t.endpoint.ID)
	if err != nil {
		return nil, err
	}
	for _, item := range list {
		if item.State == "running" || item.State == "restarting" {
			continue
		}
		if dockertypes.IsManagedInfrastructureSummary(item) || ext.ProtectsContainer(item.ID, item.Mounts) {
			return utils.WriteAccessDeniedResponse()
		}
	}
	return t.executeDockerRequest(r)
}
