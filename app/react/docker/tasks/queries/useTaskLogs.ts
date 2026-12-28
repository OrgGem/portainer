import { parseAxiosError } from '@/portainer/services/axios/axios';
import { EnvironmentId } from '@/react/portainer/environments/types';
import { TaskId, TaskLogsParams } from '@/react/docker/tasks/types';
import { getDockerLogs } from '@/react/docker/queries/utils/getDockerLogs';

import { buildDockerProxyUrl } from '../../proxy/queries/buildDockerProxyUrl';

export async function getTaskLogs(
  environmentId: EnvironmentId,
  taskId: TaskId,
  params?: TaskLogsParams
): Promise<string> {
  try {
    return await getDockerLogs(
      buildDockerProxyUrl(environmentId, 'tasks', taskId, 'logs'),
      params
    );
  } catch (e) {
    throw parseAxiosError(e, 'Unable to get task logs');
  }
}
