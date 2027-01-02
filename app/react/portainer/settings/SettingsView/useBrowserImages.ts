import { useQuery } from '@tanstack/react-query';
import { ImageSummary } from 'docker-types';
import { uniqBy } from 'lodash';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';
import { buildDockerProxyUrl } from '@/react/docker/proxy/queries/buildDockerProxyUrl';
import { queryKeys } from '@/react/docker/proxy/queries/images/queryKeys';
import { withFiltersQueryParam } from '@/react/docker/proxy/queries/utils';
import { EnvironmentId } from '@/react/portainer/environments/types';

// The labels the Server accepts, one set per supported image. Docker requires
// every label of a set.
const runtimeLabels = [
  [
    'org.label-schema.name=firefox-esr',
    'org.label-schema.vcs-url=https://github.com/jlesage/docker-firefox-esr',
  ],
  ['io.portainer.browser.runtime=firefox-esr-v1'],
];

// Images of one environment that a remote browser session can run.
export function useBrowserImages(environmentId?: EnvironmentId) {
  return useQuery(
    [...queryKeys.list(environmentId || 0), 'browser-runtime'],
    () => getBrowserImages(environmentId!),
    { enabled: !!environmentId }
  );
}

async function getBrowserImages(environmentId: EnvironmentId) {
  try {
    const lists = await Promise.all(
      runtimeLabels.map((label) =>
        axios.get<ImageSummary[]>(
          buildDockerProxyUrl(environmentId, 'images', 'json'),
          { params: withFiltersQueryParam({ label }) }
        )
      )
    );
    return uniqBy(
      lists.flatMap(({ data }) => data),
      (image) => image.Id
    );
  } catch (err) {
    throw parseAxiosError(err, 'Unable to list images');
  }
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
