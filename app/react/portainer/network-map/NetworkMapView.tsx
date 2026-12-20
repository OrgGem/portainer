import { useState } from 'react';
import { useCurrentStateAndParams } from '@uirouter/react';
import { useIsFetching, useQuery, useQueryClient } from '@tanstack/react-query';
import { Check, RefreshCw, Server } from 'lucide-react';

import axios from '@/portainer/services/axios/axios';
import type { DockerContainerResponse } from '@/react/docker/containers/types/response';
import type { NetworkListResponseItem } from '@/react/docker/networks/queries/useNetworks';
import { buildDockerProxyUrl } from '@/react/docker/proxy/queries/buildDockerProxyUrl';
import { useCurrentUser } from '@/react/hooks/useUser';
import type { Environment } from '@/react/portainer/environments/types';

import { confirmGenericDiscard } from '@@/modals/confirm';
import { PageHeader } from '@@/PageHeader';

import type { Diagram } from './diagram';
import { getDiagram } from './diagramApi';
import { supportsNetworkMap } from './supportsNetworkMap';
import { Host, Inventory, inventory } from './graph';
import { useMapLayers } from './useMapLayers';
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
  const denied: number[] = [];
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
          [networks, containers].some(
            (r) =>
              r.status === 'rejected' &&
              [401, 403].includes(r.reason?.response?.status)
          )
        )
          denied.push(host.Id);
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
    denied,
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
  const diagramId =
    typeof params.diagramId === 'string' ? params.diagramId : '';
  const diagram = useQuery({
    ...options,
    queryKey: ['network-map', user.Id, 'diagram', diagramId],
    queryFn: ({ signal }) => getDiagram(diagramId, signal),
    enabled: isPureAdmin && !!diagramId,
  });
  const invalidScope =
    hosts.data &&
    diagram.data?.body.environmentIds.some(
      (id) => !hosts.data.some((h) => h.Id === id)
    );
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
        {diagramId && diagram.isLoading && <p>Opening diagram…</p>}
        {(diagram.isError || invalidScope) && (
          <p role="alert">
            Diagram unavailable. Check your access to the diagram and its
            environments. <a href="#!/network-map">Open Network map</a>
          </p>
        )}
        {hosts.data &&
          !invalidScope &&
          (!diagramId || diagram.data) &&
          (hosts.data.length ? (
            <EnvironmentPicker
              key={JSON.stringify([
                user.Id,
                params.environmentId,
                params.focus,
                diagramId,
              ])}
              initialFocus={
                typeof params.focus === 'string' ? params.focus : undefined
              }
              initialDiagram={diagram.data}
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
  initialFocus,
  initialDiagram,
  userId,
}: {
  hosts: Host[];
  initial: number;
  initialFocus?: string;
  initialDiagram?: Diagram;
  userId: number;
}) {
  const [opened, setOpened] = useState(initialDiagram);
  const [infrastructure, setInfrastructure] = useState(!!initialDiagram);
  const [dirty, setDirty] = useState(false);
  const [ids, setIds] = useState(
    () =>
      initialDiagram?.body.environmentIds ||
      hosts.filter((h) => h.Id === (initial || hosts[0].Id)).map((h) => h.Id)
  );
  const [interval, setIntervalMs] = useState(0);
  const [applied, setApplied] = useState(ids);
  async function applySelection(scope: number[], diagram?: Diagram) {
    if (!diagram && dirty && !(await confirmGenericDiscard())) return;
    setDirty(false);
    setOpened(diagram);
    setInfrastructure(!!diagram);
    setIds(scope);
    setApplied(scope);
  }
  const pending =
    ids.length !== applied.length || ids.some((id) => !applied.includes(id));
  const selected = hosts.filter((h) => applied.includes(h.Id));
  const loadingLayers = useIsFetching({
    queryKey: ['network-map', userId, 'layers'],
  });
  const cache = useQueryClient();
  const queryKey = ['network-map', userId, 'inventory', selected];
  const result = useQuery({
    ...options,
    queryKey,
    queryFn: ({ signal }) => getInventories(selected, signal),
    // Resource references on edges must point to nodes from the same snapshot.
    structuralSharing: false,
    onSuccess: (data) => {
      if (data.denied.length) {
        setOpened(undefined);
        setDirty(false);
      }
    },
    // Arm a new interval only after both inventory requests have settled.
    // React Query pauses background intervals while the tab is hidden.
    refetchInterval: (_, query) =>
      interval &&
      !pending &&
      !loadingLayers &&
      query.state.fetchStatus === 'idle'
        ? Math.max(30000, interval)
        : false,
    refetchIntervalInBackground: false,
    enabled: !!selected.length,
  });

  const { projected, controls } = useMapLayers(
    userId,
    result.data?.inventories,
    result.dataUpdatedAt,
    (denied) => {
      // Remove the entire denied environment. Turning layers off must not
      // reveal a previous inventory after the server has withdrawn access.
      setOpened(undefined);
      setDirty(false);
      cache.setQueryData<typeof result.data>(
        queryKey,
        (data) =>
          data && {
            denied: Array.from(new Set([...data.denied, ...denied])),
            inventories: data.inventories.filter(
              (i) => !denied.includes(i.host.Id)
            ),
            failed: selected.filter(
              (h) =>
                denied.includes(h.Id) || data.failed.some((f) => f.Id === h.Id)
            ),
          }
      );
    },
    infrastructure
  );

  const allowed = selected.filter(
    (host) => !result.data?.denied.includes(host.Id)
  );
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
        <label className={styles.refresh}>
          Auto-refresh
          <select
            value={interval}
            onChange={(e) => setIntervalMs(Number(e.target.value))}
          >
            <option value={0}>Off</option>
            {[30, 60, 120].map((seconds) => (
              <option key={seconds} value={seconds * 1000}>
                {seconds}s
              </option>
            ))}
          </select>
        </label>
        {pending ? (
          <button type="button" onClick={() => applySelection(ids)}>
            <Check size={14} /> Apply selection
          </button>
        ) : (
          <button
            type="button"
            disabled={!selected.length || result.isFetching || !!loadingLayers}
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
      {!!allowed.length && result.data && (
        <MapPanel
          key={JSON.stringify([applied, opened?.id, result.data.denied])}
          hosts={allowed}
          onInfrastructure={setInfrastructure}
          initialDiagram={result.data.denied.length ? undefined : opened}
          onDirty={setDirty}
          onOpen={(doc) => {
            const validScope = doc.body.environmentIds.filter((id) =>
              hosts.some((h) => h.Id === id)
            );
            applySelection(validScope.length ? validScope : applied, doc);
          }}
          initialFocus={
            selected.length === 1 && selected[0].Id === initial
              ? initialFocus
              : undefined
          }
          userId={userId}
          inventories={projected || []}
          controls={controls}
          updated={result.dataUpdatedAt}
        />
      )}
    </>
  );
}
