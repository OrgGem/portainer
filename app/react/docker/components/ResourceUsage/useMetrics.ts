import {
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';

import axios from '@/portainer/services/axios/axios';
import { UserContext } from '@/react/hooks/useUser';
import { withAgentTargetHeader } from '@/react/docker/proxy/queries/utils';

import { ResourceUsage } from './types';

export const minimumDelay = 30000;

const maxConcurrentMetrics = 6;
const queue: Array<() => void> = [];
let active = 0;

function acquireSlot(signal?: AbortSignal) {
  if (signal?.aborted) {
    return Promise.reject(new Error('Cancelled'));
  }
  if (active < maxConcurrentMetrics) {
    active += 1;
    return Promise.resolve();
  }
  return new Promise<void>((resolve, reject) => {
    function onAbort() {
      const idx = queue.indexOf(grant);
      if (idx >= 0) queue.splice(idx, 1);
      reject(new Error('Cancelled'));
    }
    function grant() {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }
    signal?.addEventListener('abort', onAbort, { once: true });
    queue.push(grant);
  });
}

function releaseSlot() {
  const next = queue.shift();
  if (next) next();
  else active -= 1;
}

interface MetricReader<T> {
  url: string;
  load: (signal?: AbortSignal) => Promise<T>;
}

async function read<T>(
  path: string,
  observed: () => boolean,
  onSkip: () => void,
  signal?: AbortSignal,
  node?: string,
  reader?: MetricReader<T>
) {
  await acquireSlot(signal);
  try {
    if (signal?.aborted || document.hidden || !observed()) {
      onSkip();
      throw new Error('Sample cancelled');
    }
    if (reader) return await reader.load(signal);
    const { data } = await axios.get<T>(path, {
      headers: withAgentTargetHeader(node),
      timeout: 30000,
      signal,
    });
    return data;
  } finally {
    releaseSlot();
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
  view?:
    | 'inventory'
    | 'containers'
    | 'workloads'
    | MetricReader<T>
    | `/stacks/log-mappings/${string}`
) {
  const user = useContext(UserContext)?.user?.Id;
  let path = containerId ? `/containers/${containerId}/metrics` : '/metrics';
  if (view === 'containers') path = '/containers/metrics';
  if (view === 'workloads') path = '/monitoring/metrics?view=workloads';
  const url =
    typeof view === 'object'
      ? view.url
      : view === 'inventory'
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
  const queryKey = useMemo(
    () => ['resource-metrics', user, url, node || ''] as const,
    [user, url, node]
  );
  const cancelSilently = useCallback(() => {
    void client.cancelQueries({ queryKey, exact: true }, { revert: true });
  }, [client, queryKey]);
  useEffect(() => {
    if (!visible) cancelSilently();
  }, [visible, cancelSilently]);
  useEffect(() => {
    if (!enabled) {
      let stale = false;
      queueMicrotask(() => {
        if (stale) return;
        const entry = client.getQueryCache().find(queryKey);
        if (!entry || entry.getObserversCount() <= 1) cancelSilently();
      });
      return () => {
        stale = true;
      };
    }
    return undefined;
  }, [enabled, client, queryKey, cancelSilently]);
  useEffect(
    () => () => {
      queueMicrotask(() => {
        if (!client.getQueryCache().find(queryKey)?.getObserversCount()) {
          cancelSilently();
        }
      });
    },
    [client, queryKey, cancelSilently]
  );
  const query = useQuery<T>({
    queryKey,
    queryFn: ({ signal }) =>
      read<T>(
        url,
        () => !!client.getQueryCache().find(queryKey)?.getObserversCount(),
        cancelSilently,
        signal,
        node,
        typeof view === 'object' ? view : undefined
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
    const manual = refresh > end;
    const wait = manual
      ? minimumDelay
      : Math.max(
          minimumDelay,
          interval,
          Math.min(300000, minimumDelay * 2 ** errors.current)
        );
    const timer = setTimeout(
      () => {
        // Another reader of this query may have just refreshed it, before
        // this one was rendered again and could reschedule.
        const state = client.getQueryState(queryKey);
        const latest = Math.max(
          state?.dataUpdatedAt || 0,
          state?.errorUpdatedAt || 0
        );
        if (latest <= end && !document.hidden) {
          refetch({ cancelRefetch: false });
        }
      },
      Math.max(0, end + wait - Date.now())
    );
    return () => clearTimeout(timer);
  }, [
    enabled,
    visible,
    isFetching,
    end,
    interval,
    refetch,
    refresh,
    client,
    queryKey,
  ]);
  return { ...query, queryKey, refresh: () => setRefresh(Date.now()) };
}
