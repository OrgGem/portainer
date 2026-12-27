import { useRef } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import { EnvironmentId } from '@/react/portainer/environments/types';

import { queryKeys } from '../queries/query-keys';

import {
  canFollow,
  continueParams,
  LogFilters,
  LogParams,
  LogSearchResult,
  mergeResults,
  searchLogs,
  toLogParams,
} from './logSearch';

const REFRESH_INTERVAL = 3000;

export function useLogSearch({
  environmentId,
  containerId,
  nodeName,
  filters,
  page,
  autoRefresh,
}: {
  environmentId: EnvironmentId;
  containerId: string;
  nodeName?: string;
  filters: LogFilters;
  /** Another part of the result, replacing the time range of the filters */
  page?: LogParams;
  autoRefresh: boolean;
}) {
  const queryClient = useQueryClient();
  const queryKey = [
    ...queryKeys.container(environmentId, containerId),
    'logs',
    nodeName,
    filters,
    page,
  ];
  const following = autoRefresh && !page && canFollow(filters);

  const query = useQuery(
    queryKey,
    ({ signal }) =>
      searchLogs(
        environmentId,
        containerId,
        nodeName,
        page || toLogParams(filters),
        signal
      ),
    {
      keepPreviousData: true,
      cacheTime: 0,
      staleTime: Infinity,
      retry: false,
      refetchOnWindowFocus: false,
      refetchOnReconnect: false,
      refetchInterval: (_, q) =>
        following && q.state.status !== 'error' ? REFRESH_INTERVAL : false,
    }
  );

  // A search that ran out of time is read on from where it stopped.
  const abort = useRef<AbortController>();
  const resume = useMutation(
    async (result: LogSearchResult) => {
      abort.current = new AbortController();
      const next = await searchLogs(
        environmentId,
        containerId,
        nodeName,
        continueParams(result),
        abort.current.signal
      );
      return mergeResults(result, next);
    },
    {
      onSuccess: (merged) => queryClient.setQueryData(queryKey, merged),
    }
  );

  return {
    query,
    following,
    resume,
    cancel() {
      abort.current?.abort();
      resume.reset();
      queryClient.cancelQueries(queryKey);
    },
  };
}
