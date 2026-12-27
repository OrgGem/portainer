package docker

import (
	"bytes"
	// The body is judged with the same decoder the Docker daemon uses, so the
	// proxy and the daemon agree on which value "Privileged" ends up with.
	"encoding/json"
	"io"
	"net/http"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
)

// decorateExecCreationOperation stops an exec from gaining privileges that its
// caller could not give to a new container.
func (transport *Transport) decorateExecCreationOperation(request *http.Request, containerID string) (*http.Response, error) {
	tokenData, err := security.RetrieveTokenData(request)
	if err != nil {
		return nil, err
	}

	if tokenData.Role != portainer.AdministratorRole {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}

		var exec struct {
			Privileged bool `json:"Privileged"`
		}
		if err := json.Unmarshal(body, &exec); err != nil {
			return nil, err
		}
		request.Body = io.NopCloser(bytes.NewReader(body))

		if exec.Privileged {
			allowed, err := transport.canExecPrivileged(request)
			if err != nil {
				return nil, err
			}
			if !allowed {
				return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, ErrPrivilegedModeForbidden
			}
		}
	}

	return transport.restrictedResourceOperation(request, containerID, containerID, portainer.ContainerResourceControl, false)
}

// canExecPrivileged applies the container creation rules for privileged mode to
// a user who is not a global administrator. Operators never qualify: their role
// operates existing workloads and may not raise what those can do.
func (transport *Transport) canExecPrivileged(request *http.Request) (bool, error) {
	ext, err := security.ReadExternalCollectorResources(transport.dataStore.Connection(), transport.endpoint.ID)
	if err != nil || ext.HasCollector() {
		return false, err
	}

	access, err := transport.standaloneAccess(request)
	if err != nil {
		return false, err
	}
	if access != nil && (access.Domain != nil || access.Role == portainer.StandaloneOperator) {
		return false, nil
	}
	if access.EnvironmentAdmin() {
		return true, nil
	}

	settings, err := transport.fetchEndpointSecuritySettings()
	if err != nil {
		return false, err
	}
	return CheckPrivilegedModeRestriction(settings, true) == nil, nil
}
