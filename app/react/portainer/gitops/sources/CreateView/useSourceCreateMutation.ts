import { useMutation, useQueryClient } from '@tanstack/react-query';

import { gitOpsSourcesCreateGit } from '@api/sdk.gen';
import { type SourcesGitSourceCreatePayload } from '@api/types.gen';

import { withError, withInvalidate } from '@/react-tools/react-query';

import { credentialQueryKeys } from '../../credentials/api';
import { sourceQueryKeys } from '../queries/query-keys';

export type CreateSourcePayload = {
  type: 'git' | 'registry' | 'helm';
  git: SourcesGitSourceCreatePayload;
};

export function useCreateSourceMutation() {
  const queryClient = useQueryClient();

  return useMutation({
    cacheTime: 0,
    mutationFn: createSource,
    ...withError('Unable to create source'),
    ...withInvalidate(queryClient, [sourceQueryKeys.all, credentialQueryKeys]),
  });
}

async function createSource(payload: CreateSourcePayload) {
  const { data } = await gitOpsSourcesCreateGit({ body: payload.git });
  return data;
}
