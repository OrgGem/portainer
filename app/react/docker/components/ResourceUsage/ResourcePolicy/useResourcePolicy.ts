import {
  useIsMutating,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query';
import type { AxiosError } from 'axios';

import axios from '@/portainer/services/axios/axios';

import { useMetrics } from '../useMetrics';

import { Policy, Status } from './types';

interface Request {
  revision: number;
  policy?: Policy;
}

export function useResourcePolicy(
  id: number,
  enabled: boolean,
  interval: number
) {
  const url = `/endpoints/${id}/resource-policy` as const;
  const client = useQueryClient();
  const mutationKey = [url];
  const updating = useIsMutating({ mutationKey }) > 0;
  const query = useMetrics<Status>(
    id,
    enabled && !updating,
    interval,
    undefined,
    undefined,
    url
  );
  const mutation = useMutation<
    Status,
    AxiosError<{ message: string }>,
    Request
  >({
    mutationKey,
    mutationFn: async ({ revision, policy }) => {
      const { data } = policy
        ? await axios.put<Status>(url, { revision, policy })
        : await axios.post<Status>(`${url}/rollback`, { revision });
      return data;
    },
    retry: false,
    onMutate: () =>
      client.cancelQueries({ queryKey: query.queryKey, exact: true }),
    onSuccess: (status) => client.setQueryData(query.queryKey, status),
    onError: (error) => {
      if (error.response?.status === 409) query.refresh();
    },
  });
  return { query, mutation };
}
