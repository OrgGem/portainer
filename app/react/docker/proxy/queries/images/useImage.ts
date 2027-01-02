import { ImageInspect } from 'docker-types';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';
import { EnvironmentId } from '@/react/portainer/environments/types';

import { buildDockerProxyUrl } from '../buildDockerProxyUrl';

// Keep the HTTP status for callers that distinguish a missing image from
// an unreachable Docker host. The proxy expects literal repository slashes.
export async function inspectImage(
  environmentId: EnvironmentId,
  reference: string,
  options?: { signal?: AbortSignal; timeout?: number }
) {
  const { data } = await axios.get<ImageInspect>(
    buildDockerProxyUrl(environmentId, 'images', reference, 'json'),
    options
  );
  return data;
}

export async function getImage(environmentId: EnvironmentId, id: string) {
  try {
    return await inspectImage(environmentId, id);
  } catch (e) {
    throw parseAxiosError(e, 'Unable to retrieve image');
  }
}
