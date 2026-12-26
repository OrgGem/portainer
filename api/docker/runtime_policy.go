package docker

import (
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

// RuntimePolicy is shared by the Docker API proxy and the recreate handler.
func RuntimePolicy(store dataservices.DataStore, endpoint *portainer.Endpoint) (portainer.RuntimeResourcePolicy, error) {
	if store == nil || !runtimepolicy.Eligible(endpoint) {
		return portainer.RuntimeResourcePolicy{}, nil
	}
	settings, err := store.Settings().Settings()
	if dataservices.IsErrObjectNotFound(err) {
		return portainer.RuntimeResourcePolicy{}, nil
	}
	if err != nil {
		return portainer.RuntimeResourcePolicy{}, err
	}
	if settings.RuntimeResourcePolicy == nil {
		return portainer.RuntimeResourcePolicy{}, nil
	}
	return settings.EffectiveRuntimeResourcePolicy(), nil
}
