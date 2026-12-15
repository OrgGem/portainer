import { useContext, useEffect, useRef, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';

import axios from '@/portainer/services/axios/axios';
import { UserContext } from '@/react/hooks/useUser';
import { withAgentTargetHeader } from '@/react/docker/proxy/queries/utils';

import { ResourceUsage } from './types';

export const minimumDelay = 30000;

const queue: Array<() => void> = [];
let active = 0;
async function read<T>(path: string, observed: () => boolean, node?: string) {
  if (active >= 3) await new Promise<void>((resolve) => queue.push(resolve));
  else active += 1;
  try {
    if (document.hidden || !observed())
      throw new Error('Sample no longer requested');
    const { data } = await axios.get<T>(path, {
      headers: withAgentTargetHeader(node),
      timeout: 22000,
    });
    return data;
  } finally {
    const next = queue.shift();
    if (next) next();
    else active -= 1;
  }
}

// One shared query per user and source. Schedule from completion, including
// failures. React Query's automatic mount/focus/reconnect triggers stay off.
export function useMetrics<T = ResourceUsage>(
  id: number,
  enabled: boolean,
  interval = minimumDelay,
  containerId?: string,
  node?: string,
  view?: 'inventory' | 'workloads' | `/stacks/log-mappings/${string}`
) {
  const user = useContext(UserContext)?.user?.Id;
  const path =
    view === 'workloads'
      ? '/monitoring/metrics?view=workloads'
      : containerId
        ? `/containers/${containerId}/metrics`
        : '/metrics';
  const url =
    view === 'inventory'
      ? '/endpoints?limit=0&excludeSnapshots=true'
      : view?.startsWith('/')
        ? view
        : `/endpoints/${id}${path}`;
  const [visible, setVisible] = useState(!document.hidden);
  useEffect(() => {
    function update() {
      setVisible(!document.hidden);
    }
    document.addEventListener('visibilitychange', update);
    return () => document.removeEventListener('visibilitychange', update);
  }, []);
  const client = useQueryClient();
  const queryKey = ['resource-metrics', user, url, node || ''];
  const query = useQuery<T>({
    queryKey,
    queryFn: () =>
      read<T>(
        url,
        () => !!client.getQueryCache().find(queryKey)?.getObserversCount(),
        node
      ),
    enabled: false,
    cacheTime: 300000,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchOnMount: false,
  });
  const { dataUpdatedAt, errorUpdatedAt, refetch, isFetching } = query;
  const end = Math.max(dataUpdatedAt, errorUpdatedAt);
  const errors = useRef(0);
  useEffect(() => {
    errors.current =
      errorUpdatedAt > dataUpdatedAt ? Math.min(4, errors.current + 1) : 0;
  }, [errorUpdatedAt, dataUpdatedAt]);
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    if (
      !enabled ||
      !visible ||
      isFetching ||
      (!interval && end && refresh <= end)
    )
      return undefined;
    const wait = Math.max(
      minimumDelay,
      refresh > end ? 0 : interval,
      Math.min(300000, minimumDelay * 2 ** errors.current)
    );
    const timer = setTimeout(
      () => {
        if (!document.hidden) refetch({ cancelRefetch: false });
      },
      Math.max(0, end + wait - Date.now())
    );
    return () => clearTimeout(timer);
  }, [enabled, visible, isFetching, end, interval, refetch, refresh]);
  return { ...query, refresh: () => setRefresh(Date.now()) };
}
