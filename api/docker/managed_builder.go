package docker

import (
	"github.com/docker/docker/api/types/container"
	"slices"
	"strings"
)

// Managed Compose builders are infrastructure, not application workloads.
// Check both names and the marker so renaming does not remove protection.
func IsManagedComposeBuilder(c container.InspectResponse) bool {
	return (c.ContainerJSONBase != nil && strings.HasPrefix(strings.TrimPrefix(c.Name, "/"), "buildx_buildkit_portainer-compose-")) ||
		(c.Config != nil && slices.Contains(c.Config.Env, "PORTAINER_MANAGED_COMPOSE_BUILDER=1"))
}

// Managed log collectors, workers and short-lived helper containers are
// global-admin infrastructure and must not be mutated or exec'd by scoped roles.
func IsManagedLogCollector(c container.InspectResponse) bool {
	if c.ContainerJSONBase != nil {
		name := strings.TrimPrefix(c.Name, "/")
		if name == "portainer-vector" || strings.HasPrefix(name, "portainer-logstore-") {
			return true
		}
	}
	if c.Config != nil && c.Config.Labels != nil {
		for _, key := range []string{
			"io.portainer.log-export.environment",
			"io.portainer.log-export.storage-worker",
			"io.portainer.log-export.change",
			"io.portainer.log-export.helper",
		} {
			if c.Config.Labels[key] != "" {
				return true
			}
		}
	}
	return false
}

// IsManagedLogCollectorVolume matches the private export, config and data
// volumes owned by Portainer-managed Vector collectors.
func IsManagedLogCollectorVolume(name string) bool {
	return strings.HasPrefix(name, "portainer-vector-") || strings.HasPrefix(name, "portainer-traffic-")
}

func IsManagedGateway(c container.InspectResponse) bool {
	return c.Config != nil && c.Config.Labels["io.portainer.traffic.owner"] != ""
}
