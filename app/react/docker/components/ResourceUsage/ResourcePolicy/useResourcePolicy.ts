import {
  useIsMutating,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query';
import type { AxiosError } from 'axios';

import {
  endpointResourcePolicy,
  endpointResourcePolicyRollback,
  endpointResourcePolicyUpdate,
} from '@api/sdk.gen';
import type { AdaptiveStatus } from '@api/types.gen';

import { useMetrics } from '../useMetrics';

import { Policy, Status } from './types';

interface Request {
  revision: number;
  policy?: Policy;
  releaseId?: string;
  memoryInventoryToken?: string;
}

function statusFrom(data: AdaptiveStatus): Status {
  if (
    !data.policy?.mode ||
    data.revision === undefined ||
    !data.sample ||
    !data.workloads ||
    !data.history
  ) {
    throw new Error('Incomplete resource policy status');
  }
  return data as Status;
}

export function useResourcePolicy(
  id: number,
  enabled: boolean,
  interval: number
) {
  const url = `/endpoints/${id}/resource-policy`;
  const client = useQueryClient();
  const mutationKey = [url];
  const updating = useIsMutating({ mutationKey }) > 0;
  const query = useMetrics<Status>(
    id,
    enabled && !updating,
    interval,
    undefined,
    undefined,
    {
      url,
      load: async (signal) => {
        const { data } = await endpointResourcePolicy({
          path: { id },
          timeout: 30000,
          signal,
        });
        return statusFrom(data);
      },
    }
  );
  const mutation = useMutation<
    Status,
    AxiosError<{ message: string }>,
    Request
  >({
    mutationKey,
    mutationFn: async ({
      revision,
      policy,
      releaseId,
      memoryInventoryToken,
    }) => {
      const { data } =
        policy || releaseId
          ? await endpointResourcePolicyUpdate({
              path: { id },
              body: policy
                ? {
                    revision,
                    policy,
                    ...(memoryInventoryToken && { memoryInventoryToken }),
                  }
                : { revision, releaseId },
            })
          : await endpointResourcePolicyRollback({
              path: { id },
              body: { revision },
            });
      return statusFrom(data);
    },
    retry: false,
    onMutate: () =>
      client.cancelQueries({ queryKey: query.queryKey, exact: true }),
    onSuccess: (status) => client.setQueryData(query.queryKey, status),
    onSettled: async (_, error, request) => {
      // Rollback saves Observe Only before attempting Docker changes.
      // Even an error can mean the stored mode or revision has changed.
      if (!request.policy || error?.response?.status === 409) {
        await query.refetch();
      }
    },
  });
  return { query, mutation };
}
