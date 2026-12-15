import {
  ContainerEngine,
  Environment,
  EnvironmentType,
} from '@/react/portainer/environments/types';

export function supportsNetworkMap(environment: Environment) {
  return (
    environment.ContainerEngine !== ContainerEngine.Podman &&
    (environment.Type === EnvironmentType.Docker ||
      environment.Type === EnvironmentType.AgentOnDocker)
  );
}
