import { useMutation, useQueryClient } from '@tanstack/react-query';

import { gitOpsSourcesUpdateGit } from '@api/sdk.gen';

import { withError } from '@/react-tools/react-query';
import { SourcesGitSourceUpdatePayload } from '@/react/portainer/generated-api/portainer/types.gen';

import { credentialQueryKeys } from '../../credentials/api';
import { Source } from '../types';

import { sourceQueryKeys } from './query-keys';

export type UpdateSourcePayload = SourcesGitSourceUpdatePayload;

async function updateSource(
  id: Source['id'],
  payload: UpdateSourcePayload
): Promise<void> {
  await gitOpsSourcesUpdateGit({ path: { id }, body: payload });
}

export function useUpdateSourceMutation(id: Source['id']) {
  const queryClient = useQueryClient();

  return useMutation({
    cacheTime: 0,
    mutationFn: (payload: UpdateSourcePayload) => updateSource(id, payload),
    onSuccess: () => {
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: sourceQueryKeys.all }),
        queryClient.invalidateQueries({ queryKey: credentialQueryKeys }),
      ]);
    },
    ...withError('Unable to update source'),
  });
}
