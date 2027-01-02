import { baseHref } from '@/portainer/helpers/pathHelper';
import {
  ContainerEngine,
  Environment,
  EnvironmentType,
} from '@/react/portainer/environments/types';

import { ContainerDetailsResponse } from '../queries/useContainer';

// Browser sessions run on a standalone Linux Docker host that the Server
// reaches through its local socket or an Agent.
export function supportsBrowserEnvironment(environment: Environment) {
  const snapshot = environment.Snapshots?.[0];
  return (
    (environment.Type === EnvironmentType.AgentOnDocker ||
      (environment.Type === EnvironmentType.Docker &&
        !!environment.URL?.startsWith('unix://'))) &&
    environment.ContainerEngine !== ContainerEngine.Podman &&
    !snapshot?.Swarm &&
    !snapshot?.IsPodman
  );
}

export function supportsBrowser(
  environment: Environment,
  container: ContainerDetailsResponse
) {
  const mode = container.HostConfig?.NetworkMode;
  const labels = container.Config?.Labels;
  // Hide clearly unsupported targets. The server checks live Docker state,
  // including protected infrastructure and available host resources.
  return (
    supportsBrowserEnvironment(environment) &&
    (!container.Platform || container.Platform === 'linux') &&
    !container.IsPortainer &&
    !container.HostConfig?.Privileged &&
    !container.Mounts?.some(
      ({ Source, Destination }) =>
        Source?.endsWith('/docker.sock') ||
        Destination?.endsWith('/docker.sock')
    ) &&
    !labels?.['io.portainer.browser.session'] &&
    !labels?.['io.portainer.browser.runtime'] &&
    !labels?.['io.portainer.traffic.owner'] &&
    !labels?.['io.portainer.log-export.environment'] &&
    labels?.['io.portainer.agent'] !== 'true' &&
    labels?.['io.portainer.memory.protected'] !== 'true' &&
    !labels?.['com.docker.swarm.service.id'] &&
    !!container.Id &&
    !!container.State?.Running &&
    !container.State.Paused &&
    !container.State.Restarting &&
    mode !== 'host' &&
    !mode?.startsWith('container:')
  );
}

// Port keys are container ports. Never offer the host port of a published binding.
export function containerPorts(container: ContainerDetailsResponse) {
  const keys = [
    ...Object.keys(container.Config?.ExposedPorts || {}),
    ...Object.keys(container.NetworkSettings?.Ports || {}),
  ];
  const ports = keys
    .filter((key) => /^\d+\/tcp$/.test(key))
    .map((key) => parseInt(key, 10))
    .filter((port) => port > 0 && port <= 65535);
  return Array.from(new Set(ports)).sort((a, b) => a - b);
}

export function validPath(path: string) {
  return (
    path.startsWith('/') &&
    !path.startsWith('//') &&
    path.length <= 512 &&
    !/[^a-zA-Z0-9._~/-]/.test(path)
  );
}

export function browserSocketUrl(
  endpointId: number,
  id: string,
  protocol: string,
  port: string,
  path: string
) {
  const url = new URL(
    `${baseHref()}api/websocket/browser`,
    window.location.href
  );
  if (url.origin !== window.location.origin) {
    throw new Error(
      'Remote browser sessions require a same-origin connection.'
    );
  }
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
  url.search = new URLSearchParams({
    endpointId: String(endpointId),
    id,
    protocol,
    port,
    path,
  }).toString();
  return url.toString();
}
