import { useState } from 'react';
import { useCurrentStateAndParams } from '@uirouter/react';
import { useQuery } from '@tanstack/react-query';
import { Check, RefreshCw, Server } from 'lucide-react';

import axios from '@/portainer/services/axios/axios';
import type { DockerContainerResponse } from '@/react/docker/containers/types/response';
import type { NetworkListResponseItem } from '@/react/docker/networks/queries/useNetworks';
import { buildDockerProxyUrl } from '@/react/docker/proxy/queries/buildDockerProxyUrl';
import { useCurrentUser } from '@/react/hooks/useUser';
import type { Environment } from '@/react/portainer/environments/types';

import { PageHeader } from '@@/PageHeader';

import { supportsNetworkMap } from './supportsNetworkMap';
import { Host, Inventory, inventory } from './graph';
import { MapPanel } from './MapPanel';
import styles from './NetworkMap.module.css';

const options = {
  retry: false,
  refetchOnWindowFocus: false,
  refetchOnReconnect: false,
  cacheTime: 0,
};

async function getHosts(signal?: AbortSignal): Promise<Host[]> {
  const { data } = await axios.get<Environment[]>('endpoints', {
    params: { limit: 0, excludeSnapshots: true },
    signal,
  });
  return data
    .filter(supportsNetworkMap)
    .map(({ Id, Name, Type }) => ({ Id, Name, Type }));
}

async function getInventories(hosts: Host[], signal?: AbortSignal) {
  const entries = new Map<number, Inventory>();
  const queue = hosts.slice();
  async function worker() {
    while (queue.length && !signal?.aborted) {
      const host = queue.shift();
      if (!host) return;
      const config = { signal, timeout: 15000 };
      try {
        // Finish both requests before starting the next host, including on failure.
        const [networks, containers] = await Promise.allSettled([
          axios.get<NetworkListResponseItem[]>(
            buildDockerProxyUrl(host.Id, 'networks'),
            config
          ),
          axios.get<DockerContainerResponse[]>(
            buildDockerProxyUrl(host.Id, 'containers', 'json'),
            { ...config, params: { all: true } }
          ),
        ]);
        if (
          networks.status === 'fulfilled' &&
          containers.status === 'fulfilled'
        ) {
          entries.set(
            host.Id,
            inventory(host, networks.value.data, containers.value.data)
          );
        }
      } catch {
        // Malformed responses should only affect the host that returned them.
      }
    }
  }
  await Promise.all([worker(), worker(), worker()]);
  return {
    inventories: hosts.flatMap((h) => entries.get(h.Id) || []),
    failed: hosts.filter((h) => !entries.has(h.Id)),
  };
}

export function NetworkMapView() {
  const { user, isPureAdmin } = useCurrentUser();
  const { params } = useCurrentStateAndParams();
  const hosts = useQuery({
    ...options,
    queryKey: ['network-map', user.Id, 'hosts'],
    queryFn: ({ signal }) => getHosts(signal),
    enabled: isPureAdmin,
  });
  if (!isPureAdmin) return <p>Administrator access required.</p>;

  return (
    <>
      <PageHeader title="Network map" breadcrumbs={['Network map']} />
      <div className={styles.page}>
        {hosts.isLoading && <p>Loading environments…</p>}
        {hosts.isError && (
          <p role="alert">
            Unable to list environments.{' '}
            <button type="button" onClick={() => hosts.refetch()}>
              Retry
            </button>
          </p>
        )}
        {hosts.data &&
          (hosts.data.length ? (
            <EnvironmentPicker
              key={params.environmentId}
              hosts={hosts.data}
              initial={Number(params.environmentId)}
              userId={user.Id}
            />
          ) : (
            <p>No Docker or Agent environments available.</p>
          ))}
      </div>
    </>
  );
}

function EnvironmentPicker({
  hosts,
  initial,
  userId,
}: {
  hosts: Host[];
  initial: number;
  userId: number;
}) {
  const [ids, setIds] = useState(() =>
    hosts.filter((h) => h.Id === (initial || hosts[0].Id)).map((h) => h.Id)
  );
  const [applied, setApplied] = useState(ids);
  const pending =
    ids.length !== applied.length || ids.some((id) => !applied.includes(id));
  const selected = hosts.filter((h) => applied.includes(h.Id));
  const result = useQuery({
    ...options,
    queryKey: ['network-map', userId, 'inventory', selected],
    queryFn: ({ signal }) => getInventories(selected, signal),
    // Resource references on edges must point to nodes from the same snapshot.
    structuralSharing: false,
    keepPreviousData: true,
    enabled: !!selected.length,
  });

  return (
    <>
      <section className={styles.bar} aria-label="Environments">
        <strong>
          <Server size={16} /> Environments
        </strong>
        {hosts.map((h) => (
          <label key={h.Id} className={styles.chip}>
            <input
              type="checkbox"
              checked={ids.includes(h.Id)}
              onChange={(e) =>
                setIds(
                  e.target.checked
                    ? [...ids, h.Id]
                    : ids.filter((id) => id !== h.Id)
                )
              }
            />
            {h.Name} <span>#{h.Id}</span>
          </label>
        ))}
        {hosts.length > 1 && (
          <button
            type="button"
            onClick={() =>
              setIds(ids.length === hosts.length ? [] : hosts.map((h) => h.Id))
            }
          >
            {ids.length === hosts.length ? 'Clear all' : 'Select all'}
          </button>
        )}
        {pending ? (
          <button
            type="button"
            className={styles.refresh}
            onClick={() => setApplied(ids)}
          >
            <Check size={14} /> Apply selection
          </button>
        ) : (
          <button
            className={styles.refresh}
            type="button"
            disabled={!selected.length || result.isFetching}
            onClick={() => result.refetch()}
          >
            <RefreshCw size={14} /> {result.isFetching ? 'Loading…' : 'Refresh'}
          </button>
        )}
      </section>
      {!selected.length && (
        <p>Select one or more environments to view the map.</p>
      )}
      {!!selected.length && result.isFetching && (
        <p role="status">Loading map…</p>
      )}
      {result.isError && (
        <p role="alert">Unable to load the map. Refresh to try again.</p>
      )}
      {!!selected.length && !!result.data?.failed.length && (
        <p className={styles.notice} role="alert">
          Inventory unavailable for{' '}
          {result.data.failed.map((h) => h.Name).join(', ')}. Refresh to retry.
        </p>
      )}
      {!!selected.length && !!result.data?.inventories.length && (
        <MapPanel
          key={userId}
          userId={userId}
          inventories={result.data.inventories}
          updated={result.dataUpdatedAt}
        />
      )}
    </>
  );
}
