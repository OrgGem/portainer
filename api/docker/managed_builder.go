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

var managedLogCollectorLabels = []string{
	"io.portainer.log-export.environment",
	"io.portainer.log-export.storage-worker",
	"io.portainer.log-export.change",
	"io.portainer.log-export.image-change",
	"io.portainer.log-export.helper",
	"io.portainer.log-sync.rule",
	"io.portainer.log-sync.archive",
}

func isManagedLogCollectorName(name string) bool {
	name = strings.TrimPrefix(name, "/")
	return name == "portainer-vector" ||
		strings.HasPrefix(name, "portainer-logstore-") ||
		strings.HasPrefix(name, "portainer-logsync-")
}

func hasManagedLogCollectorLabel(labels map[string]string) bool {
	for _, key := range managedLogCollectorLabels {
		if labels[key] != "" {
			return true
		}
	}
	return false
}

// Managed log collectors, workers and short-lived helper containers are
// global-admin infrastructure and must not be mutated or exec'd by scoped roles.
func IsManagedLogCollector(c container.InspectResponse) bool {
	if c.ContainerJSONBase != nil && isManagedLogCollectorName(c.Name) {
		return true
	}
	if c.Config != nil && hasManagedLogCollectorLabel(c.Config.Labels) {
		return true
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

// BrowserSessionLabel identifies transient, admin-only remote browser sessions.
const BrowserSessionLabel = "io.portainer.browser.session"

// IsManagedInfrastructureContainer returns true for Portainer-managed
// Compose builders, log collectors/workers, traffic gateways and browser sessions.
func IsManagedInfrastructureContainer(c container.InspectResponse) bool {
	return IsManagedComposeBuilder(c) || IsManagedLogCollector(c) || IsManagedGateway(c) || (c.Config != nil && c.Config.Labels[BrowserSessionLabel] != "")
}

// IsManagedInfrastructureSummary checks list-level metadata for managed
// infrastructure containers (for example before permitting container prune).
func IsManagedInfrastructureSummary(c container.Summary) bool {
	for _, n := range c.Names {
		trimmed := strings.TrimPrefix(n, "/")
		if strings.HasPrefix(trimmed, "buildx_buildkit_portainer-compose-") || isManagedLogCollectorName(trimmed) {
			return true
		}
	}
	return c.Labels[BrowserSessionLabel] != "" || hasManagedLogCollectorLabel(c.Labels) || c.Labels["io.portainer.traffic.owner"] != ""
}
