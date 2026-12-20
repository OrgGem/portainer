import { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';

import axios from '@/portainer/services/axios/axios';
import { buildDockerProxyUrl } from '@/react/docker/proxy/queries/buildDockerProxyUrl';

import type { Host, Inventory, ManagedStack } from './graph';
import { LogSnapshot, addLogMappings, matchStacks } from './logProjection';
import { addStorage, safeVolumeList, VolumeInfo } from './storage';
import type { Observed } from './observed';
import { addTraffic, Traffic } from './trafficProjection';

export const layerNames = {
  stacks: 'Managed stacks',
  traffic: 'HAProxy',
  observed: 'Observed',
  history: 'Changes',
  logs: 'Vector',
  storage: 'Volumes',
};
type Source = keyof typeof layerNames;
export const sources = Object.keys(layerNames) as Source[];

type Snapshot = {
  EndpointID: number;
  SampledAt: number;
  Stacks?: ManagedStack[];
  Traffic?: Traffic;
  History?: Traffic[];
  Logs?: LogSnapshot;
  Unavailable: Source[];
};

type Extra = {
  volumes?: VolumeInfo[];
  snapshot?: Snapshot;
  observed?: Observed;
  unavailable: Source[];
  denied: boolean;
};

async function readHost(
  host: Host,
  active: Source[],
  seconds: number,
  signal?: AbortSignal
) {
  const extra: Extra = { unavailable: [], denied: false };
  const config = { signal, timeout: 15000 };
  const requested = active.filter((s) => s !== 'storage' && s !== 'observed');
  function failed(layers: Source[], error: unknown) {
    const status = (error as { response?: { status?: number } })?.response
      ?.status;
    if (status === 401 || status === 403) extra.denied = true;
    extra.unavailable.push(...layers);
  }
  async function stored() {
    if (!requested.length) return;
    try {
      const { data } = await axios.get<Snapshot>(
        `endpoints/${host.Id}/topology`,
        {
          ...config,
          params: { layers: requested.join(',') },
        }
      );
      if (data?.EndpointID !== host.Id || !Array.isArray(data.Unavailable))
        throw new Error('Invalid topology response');
      extra.snapshot = data;
      extra.unavailable.push(
        ...requested.filter((key) => data.Unavailable.includes(key))
      );
    } catch (error) {
      failed(requested, error);
    }
  }
  async function storage() {
    if (!active.includes('storage')) return;
    try {
      const { data } = await axios.get<unknown>(
        buildDockerProxyUrl(host.Id, 'volumes'),
        config
      );
      extra.volumes = safeVolumeList(data);
    } catch (error) {
      failed(['storage'], error);
    }
  }
  if (active.includes('observed')) {
    try {
      const { data } = await axios.get<Observed>(
        `endpoints/${host.Id}/topology/observed`,
        { ...config, params: { window: seconds } }
      );
      if (
        data?.EndpointID !== host.Id ||
        data.Window !== seconds ||
        !Array.isArray(data.Routes)
      ) {
        throw new Error('Unexpected observation scope');
      }
      extra.observed = data;
    } catch (error) {
      failed(['observed'], error);
    }
  } else {
    await Promise.all([stored(), storage()]);
  }
  return extra.denied ? { denied: true, unavailable: [] } : extra;
}

async function load(
  hosts: Host[],
  active: Source[],
  seconds: number,
  signal?: AbortSignal
) {
  const results = new Map<number, Extra>();
  const pending = hosts.slice();
  async function worker() {
    while (!signal?.aborted) {
      const host = pending.shift();
      if (!host) break;
      results.set(host.Id, await readHost(host, active, seconds, signal));
    }
  }
  await Promise.all([worker(), worker(), worker()]);
  return results;
}

function project(input: Inventory, extra: Extra, observed?: Observed) {
  const snap = extra.snapshot;
  let output = snap?.Stacks ? matchStacks(input, snap.Stacks) : input;
  if (snap?.Traffic) output = addTraffic(output, snap.Traffic, observed);
  if (snap?.Logs) output = addLogMappings(output, snap.Logs);
  if (extra.volumes) output = addStorage(output, extra.volumes);
  return output;
}

function count(n: number, label: string) {
  return `${n} ${label}${n === 1 ? '' : 's'}`;
}

function describe(host: Host, extra: Extra, sample?: Extra) {
  const { snapshot: snap, volumes, unavailable, denied } = extra;
  const traffic = snap?.Traffic;
  const logs = snap?.Logs;
  const parts = [];
  if (snap?.Stacks) parts.push(count(snap.Stacks.length, 'managed stack'));
  if (traffic)
    parts.push(
      traffic.Installed
        ? `HAProxy · applied r${traffic.Revision} · ${count(traffic.Routes.length, 'route')} · ${traffic.Status}`
        : 'HAProxy not installed'
    );
  if (logs)
    parts.push(
      `Vector · ${count(logs.Rules.length, 'mapping')}${logs.ContainerID ? ' · ' + logs.SyncState : ''}`
    );
  if (volumes) parts.push(`${count(volumes.length, 'volume')} listed`);
  return {
    host,
    traffic,
    observed: sample?.observed,
    history: snap?.History,
    sampledAt: snap?.SampledAt,
    message: denied
      ? 'Access denied. Refresh to check access.'
      : parts.join('  /  '),
    warning: denied
      ? ''
      : [...unavailable, ...(sample?.unavailable || [])]
          .map((key) => layerNames[key])
          .join(', '),
    denied,
  };
}

export type MapLayers = ReturnType<typeof useMapLayers>['controls'];

// The two batches have independent query keys. A window change only reads
// counters. Toggling storage, history or Vector never re-reads access logs.
function useLayerBatch(
  userId: number,
  hosts: Host[],
  active: Source[],
  updated: number,
  deny: (ids: number[]) => void,
  seconds = 0
) {
  const scope = JSON.stringify([
    userId,
    hosts.map((h) => h.Id),
    active,
    seconds,
  ]);
  const query = useQuery({
    queryKey: ['network-map', userId, 'layers', scope, updated],
    enabled: !!hosts.length && !!active.length,
    queryFn: async ({ signal }) => ({
      scope,
      results: await load(hosts, active, seconds, signal),
    }),
    onSuccess: (data) => {
      const denied = hosts.filter((host) => data.results.get(host.Id)?.denied);
      if (denied.length) deny(denied.map((h) => h.Id));
    },
    cacheTime: 0,
    keepPreviousData: true,
    retry: false,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
  });
  // Preserve the view only for a background refresh of the exact same scope.
  // Dropped endpoints, disabled layers and failed authorizations clear immediately.
  const results =
    !query.isError && query.data?.scope === scope
      ? query.data.results
      : undefined;
  return { results, loading: query.isFetching, error: query.isError };
}

export function useMapLayers(
  userId: number,
  inventories: Inventory[] | undefined,
  updated: number,
  deny: (ids: number[]) => void,
  suspended = false
) {
  const [enabled, setEnabled] = useState<Source[]>([]);
  const [seconds, setSeconds] = useState(300);
  const observing = enabled.includes('observed');
  const needsTraffic = observing || enabled.includes('history');
  const needsStacks =
    needsTraffic || enabled.includes('traffic') || enabled.includes('logs');
  const active = sources.filter(
    (s) =>
      enabled.includes(s) ||
      (needsStacks && s === 'stacks') ||
      (needsTraffic && s === 'traffic')
  );
  const hosts = inventories?.map((i) => i.host) || [];
  const config = useLayerBatch(
    userId,
    hosts,
    suspended ? [] : active.filter((s) => s !== 'observed'),
    updated,
    deny
  );
  const samples = useLayerBatch(
    userId,
    hosts,
    observing && !suspended ? ['observed'] : [],
    updated,
    deny,
    seconds
  );
  const { results } = config;
  const flows = samples.results;
  const projected = useMemo(
    () =>
      inventories?.flatMap((input) => {
        const extra = results?.get(input.host.Id);
        const sample = flows?.get(input.host.Id);
        if (extra?.denied || sample?.denied) return [];
        return [extra ? project(input, extra, sample?.observed) : input];
      }),
    [inventories, results, flows]
  );
  const reports = hosts.flatMap((host) => {
    const extra = results?.get(host.Id);
    const sample = flows?.get(host.Id);
    return extra && !sample?.denied ? [describe(host, extra, sample)] : [];
  });
  return {
    projected,
    controls: {
      active,
      needsStacks,
      reports,
      needsTraffic,
      seconds,
      setSeconds,
      loading: config.loading || samples.loading,
      sampling: samples.loading,
      error: config.error || samples.error,
      toggle: (source: Source) =>
        setEnabled((prev) =>
          prev.includes(source)
            ? prev.filter((s) => s !== source)
            : [...prev, source]
        ),
      reset: () => setEnabled([]),
    },
  };
}
