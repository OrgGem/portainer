import { parseAxiosError } from '@/portainer/services/axios/axios';
import { EnvironmentId } from '@/react/portainer/environments/types';
import { buildUrl } from '@/react/docker/services/queries/build-url';
import { ServiceId } from '@/react/docker/services/types';
import { getDockerLogs } from '@/react/docker/queries/utils/getDockerLogs';

type ServiceLogsParams = {
  stdout?: boolean;
  stderr?: boolean;
  timestamps?: boolean;
  since?: number;
  tail?: number;
};

export async function getServiceLogs(
  environmentId: EnvironmentId,
  serviceId: ServiceId,
  params?: ServiceLogsParams
): Promise<string> {
  try {
    return await getDockerLogs(
      buildUrl(environmentId, serviceId, 'logs'),
      params
    );
  } catch (e) {
    throw parseAxiosError(e, 'Unable to get service logs');
  }
}
