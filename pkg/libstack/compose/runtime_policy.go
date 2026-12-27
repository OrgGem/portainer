package compose

import (
	"context"
	"fmt"
	"math"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/cli/cli/command"
	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

func (c *ComposeDeployer) runtimePolicy() (portainer.RuntimeResourcePolicy, error) {
	if c.GetRuntimePolicy == nil {
		return portainer.RuntimeResourcePolicy{}, nil
	}
	return c.GetRuntimePolicy()
}

func checkProjectQuarantine(daemon string, project *types.Project, prune bool) error {
	if !runtimepolicy.HasQuarantines(daemon) {
		return nil
	}
	if prune {
		if err := runtimepolicy.CheckQuarantine(daemon, runtimepolicy.Quarantine{Stack: project.Name}); err != nil {
			return err
		}
	}
	for name, svc := range project.Services {
		target := runtimepolicy.Quarantine{Name: svc.ContainerName, Stack: project.Name, Service: name}
		if err := runtimepolicy.CheckQuarantine(daemon, target); err != nil {
			return fmt.Errorf("service %q: %w", name, err)
		}
	}
	return nil
}

// admitRuntime runs after image builds and service selection. The caller
// publishes a reservation before Up and releases it when reconciliation ends.
func (c *ComposeDeployer) admitRuntime(ctx context.Context, cli *command.DockerCli, project *types.Project, prune bool) (*runtimepolicy.Admission, error) {
	policy, err := c.runtimePolicy()
	if err != nil {
		return nil, fmt.Errorf("read container runtime policy: %w", err)
	}
	admission, err := runtimepolicy.BeginReplacement(ctx, cli.Client(), policy)
	if err != nil || admission == nil {
		return admission, err
	}
	if err := checkProjectQuarantine(admission.DaemonID(), project, prune); err != nil {
		admission.Close()
		return nil, err
	}
	if admission.TrackingOnly() {
		return admission, nil
	}

	// Remove all replaced reservations before checking the desired replicas.
	// Disabled profiles and services outside a config-only deployment keep
	// their existing reservations.
	names := project.ServiceNames()
	if prune {
		admission.RemoveOrphans(project.Name, append(names, project.DisabledServiceNames()...))
	}
	for _, name := range names {
		admission.ReplaceService(project.Name, name)
	}
	for _, name := range names {
		service := project.Services[name]
		if service.GetScale() == 0 {
			continue
		}
		if service.Labels == nil {
			service.Labels = types.Labels{}
		}
		host := runtimeHostConfig(service)
		if err := admission.ApplyTo(&host, service.Labels, service.GetScale(), service.ContainerName, project.Name, name); err != nil {
			admission.Close()
			return nil, fmt.Errorf("service %q: %w", name, err)
		}
		setRuntimeConfig(&service, host)
		project.Services[name] = service
	}
	return admission, nil
}

// Compose gives nonzero deploy.resources values precedence over their service
// equivalents when building Docker's HostConfig.
func runtimeHostConfig(service types.ServiceConfig) container.HostConfig {
	host := container.HostConfig{
		Resources: container.Resources{
			NanoCPUs:          int64(service.CPUS * 1e9),
			CPUPeriod:         service.CPUPeriod,
			CPUQuota:          service.CPUQuota,
			Memory:            int64(service.MemLimit),
			MemorySwap:        int64(service.MemSwapLimit),
			MemoryReservation: int64(service.MemReservation),
		},
		StorageOpt: service.StorageOpt,
	}
	if service.Logging != nil {
		host.LogConfig = container.LogConfig{Type: service.Logging.Driver, Config: service.Logging.Options}
	}
	if service.Deploy != nil {
		resources := service.Deploy.Resources
		if limits := resources.Limits; limits != nil {
			if limits.NanoCPUs != 0 {
				host.NanoCPUs = int64(limits.NanoCPUs * 1e9)
			}
			if limits.MemoryBytes != 0 {
				host.Memory = int64(limits.MemoryBytes)
			}
		}
		if reserved := resources.Reservations; reserved != nil && reserved.MemoryBytes != 0 {
			host.MemoryReservation = int64(reserved.MemoryBytes)
		}
	}
	return host
}

func setRuntimeConfig(service *types.ServiceConfig, host container.HostConfig) {
	// Compose represents CPU counts as float32. Never round above the
	// admitted value when converting back to NanoCPUs in Docker Compose.
	service.CPUS = float32(float64(host.NanoCPUs) / 1e9)
	if int64(service.CPUS*1e9) > host.NanoCPUs {
		service.CPUS = math.Nextafter32(service.CPUS, 0)
	}
	service.CPUPeriod, service.CPUQuota = host.CPUPeriod, host.CPUQuota
	service.MemLimit = types.UnitBytes(host.Memory)
	service.MemSwapLimit = types.UnitBytes(host.MemorySwap)
	service.MemReservation = types.UnitBytes(host.MemoryReservation)
	service.StorageOpt = host.StorageOpt
	if service.Logging != nil || host.LogConfig.Type != "" || len(host.LogConfig.Config) != 0 {
		if service.Logging == nil {
			service.Logging = &types.LoggingConfig{}
		}
		service.Logging.Driver, service.Logging.Options = host.LogConfig.Type, host.LogConfig.Config
	}
	if service.Deploy != nil {
		resources := service.Deploy.Resources
		if limits := resources.Limits; limits != nil {
			limits.NanoCPUs = types.NanoCPUs(service.CPUS)
			limits.MemoryBytes = service.MemLimit
		}
		if reserved := resources.Reservations; reserved != nil {
			reserved.MemoryBytes = service.MemReservation
		}
	}
}
