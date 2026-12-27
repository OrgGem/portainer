package docker

import (
	"net/http"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/proxy/factory/utils"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/logs"

	"github.com/docker/docker/api/types/container"
	"github.com/segmentio/encoding/json"
)

// Managed collectors and external Vector carry agent and sink credentials in
// their environment, which only global administrators may read.
func (transport *Transport) hideInfrastructureEnv(responseObject map[string]any) error {
	config := utils.GetJSONObject(responseObject, "Config")
	if config == nil || config["Env"] == nil {
		return nil
	}

	data, err := json.Marshal(responseObject)
	if err != nil {
		return err
	}

	var item container.InspectResponse
	if err := json.Unmarshal(data, &item); err != nil {
		return err
	}

	protected, err := transport.isProtectedContainerInspect(item)
	if err != nil {
		return err
	}
	if protected {
		config["Env"] = []string{}
	}

	return nil
}

// "docker top" passes ps_args to ps, where "e" prints process environments.
func (transport *Transport) containerTopOperation(request *http.Request, containerID string) (*http.Response, error) {
	tokenData, err := security.RetrieveTokenData(request)
	if err != nil {
		return nil, err
	}

	if tokenData.Role != portainer.AdministratorRole && request.URL.RawQuery != "" {
		cli, err := transport.dockerClientFactory.CreateClient(transport.endpoint, request.Header.Get(portainer.PortainerAgentTargetHeader), nil)
		if err != nil {
			return nil, err
		}
		defer logs.CloseAndLogErr(cli)

		// Drop the arguments when the container cannot be identified.
		if protected, err := transport.isProtectedContainer(request.Context(), cli, containerID); err != nil || protected {
			query := request.URL.Query()
			query.Del("ps_args")
			request.URL.RawQuery = query.Encode()
		}
	}

	return transport.restrictedResourceOperation(request, containerID, containerID, portainer.ContainerResourceControl, false)
}
