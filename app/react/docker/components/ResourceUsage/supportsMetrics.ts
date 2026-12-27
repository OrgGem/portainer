import {
  Environment,
  EnvironmentType,
} from '@/react/portainer/environments/types';

export function supportsMetrics(environment: Pick<Environment, 'Type'>) {
  return [EnvironmentType.Docker, EnvironmentType.AgentOnDocker].includes(
    environment.Type
  );
}
