import { useQuery } from '@tanstack/react-query';
import { ImageSummary } from 'docker-types';

import { queryKeys } from '@/react/docker/proxy/queries/images/queryKeys';
import { inspectImage } from '@/react/docker/proxy/queries/images/useImage';
import { getImages } from '@/react/docker/proxy/queries/images/useImages';
import { EnvironmentId } from '@/react/portainer/environments/types';
import { isAxiosError } from '@/react/portainer/services/axios/utils/isAxiosError';

const firefoxLabels = {
  'org.label-schema.name': 'firefox-esr',
  'org.label-schema.vcs-url': 'https://github.com/jlesage/docker-firefox-esr',
};
const firefoxFilters = {
  label: Object.entries(firefoxLabels).map(([key, value]) => `${key}=${value}`),
};

const queryOptions = {
  retry: false,
  refetchOnWindowFocus: false,
  refetchOnReconnect: false,
  cacheTime: 0,
};
const timeout = 8000;

function isFirefox(labels?: Record<string, string>) {
  return (
    !labels?.['io.portainer.browser.runtime'] &&
    labels?.['io.portainer.agent'] !== 'true' &&
    Object.entries(firefoxLabels).every(
      ([key, value]) => labels?.[key] === value
    )
  );
}

export function useBrowserImages(environmentId?: EnvironmentId) {
  return useQuery(
    [...queryKeys.list(environmentId || 0), firefoxFilters],
    ({ signal }) =>
      getImages(environmentId!, firefoxFilters, { signal, timeout }),
    {
      ...queryOptions,
      enabled: !!environmentId,
      select: (images) => images.filter(({ Labels }) => isFirefox(Labels)),
    }
  );
}

export type ImageStatus =
  | 'available'
  | 'missing'
  | 'unsupported'
  | 'denied'
  | 'unverified';

async function checkImage(
  id: EnvironmentId,
  reference: string,
  signal?: AbortSignal
): Promise<ImageStatus> {
  // Names from a Docker host must stay within the image inspect route.
  if (
    !reference
      .split('/')
      .every(
        (part) =>
          /^[a-zA-Z0-9_:@.\[\]-]+$/.test(part) && part !== '.' && part !== '..'
      )
  ) {
    return 'unsupported';
  }

  try {
    const { Id, Config } = await inspectImage(id, reference, {
      signal,
      timeout,
    });
    if (!Id || !Config) return 'unverified';
    // Match browserImageSupported on the server. Store only the result, never
    // the image environment variables returned by Docker inspect.
    return isFirefox(Config.Labels) &&
      Object.keys(Config.Volumes || {}).every((path) => path === '/config')
      ? 'available'
      : 'unsupported';
  } catch (error) {
    const status = isAxiosError(error) && error.response?.status;
    if (status === 404) return 'missing';
    if (status === 401 || status === 403) return 'denied';
    return 'unverified';
  }
}

// The source has its own query so a slow Agent cannot hold up the form.
// Limit the remaining checks to two concurrent requests, with no polling.
async function checkOtherHosts(
  ids: EnvironmentId[],
  reference: string,
  signal?: AbortSignal
) {
  const results = new Map<EnvironmentId, ImageStatus>();
  const queue = ids.slice();
  async function worker() {
    while (queue.length && !signal?.aborted) {
      const id = queue.shift();
      if (id === undefined) return;
      results.set(id, await checkImage(id, reference, signal));
    }
  }
  await Promise.all([worker(), worker()]);
  return results;
}

export function useBrowserImageChecks(
  sourceId: EnvironmentId | undefined,
  ids: EnvironmentId[],
  reference?: string
) {
  const enabled = !!sourceId && !!reference;
  const others = ids.filter((id) => id !== sourceId);
  const source = useQuery(
    ['browser-image', sourceId, reference],
    ({ signal }) => checkImage(sourceId!, reference!, signal),
    { ...queryOptions, enabled }
  );
  const hosts = useQuery(
    ['browser-image-availability', others, reference],
    ({ signal }) => checkOtherHosts(others, reference!, signal),
    { ...queryOptions, enabled: enabled && others.length > 0 }
  );

  return {
    async verifySource() {
      // Without throwOnError a cancelled refetch can resolve with the previous
      // successful result after a source switch or after leaving Settings.
      try {
        const result = await source.refetch({ throwOnError: true });
        return result.data === 'available';
      } catch {
        return false;
      }
    },
    isChecking: source.isFetching || hosts.isFetching,
    statusFor(id: EnvironmentId) {
      if (id === sourceId) return source.isFetching ? undefined : source.data;
      return hosts.isFetching ? undefined : hosts.data?.get(id);
    },
    refresh() {
      if (!enabled) return;
      source.refetch();
      if (others.length) hosts.refetch();
    },
  };
}

// The names to offer for the images: tags, else digests, else the image ID. The
// saved name stays selectable when it is another name of one of them.
export function imageReferences(images: ImageSummary[], saved: string) {
  return images.flatMap((image) => {
    const tags = named(image.RepoTags);
    const digests = named(image.RepoDigests);
    let references = digests.length ? digests : [image.Id];
    if (tags.length) {
      references = tags;
    }
    const isOtherName =
      !references.includes(saved) && [...digests, image.Id].includes(saved);
    return isOtherName ? [saved, ...references] : references;
  });
}

// Docker lists an unnamed image as <none>:<none> or <none>@<none>.
function named(references: string[] | null | undefined) {
  return (references || []).filter((value) => !value.startsWith('<none>'));
}
