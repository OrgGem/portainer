import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';

import { Environment } from './format';
import styles from './Logs.module.css';

interface Status {
  HostID: string;
  ContainerID: string;
  Volume: string;
  Running: boolean;
  SyncState?: string;
  AppliedRevision: number;
  DesiredRevision: number;
  HotReload: boolean;
  PendingStop: boolean;
  PendingCapacity: number;
  LastVerified: number;
  Missing?: boolean;
  Paused: boolean;
  Applied: number;
  Readers: Record<string, number> | null;
  Problem: string;
}

const url = '/stacks/log-mappings/collector';
const actions = {
  install: 'Install Vector',
  start: 'Start Vector',
  stop: 'Stop Vector',
  sync: 'Sync configuration',
  remove: 'Remove collector',
};
type Action = keyof typeof actions;

export function CollectorPanel({
  environments,
  initial,
}: {
  environments: Environment[];
  initial: string;
}) {
  const [selected, select] = useState(Number(initial));
  const environment =
    environments.find((e) => e.ID === selected) || environments[0];
  return (
    <section className={styles.retention} aria-label="Vector collectors">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <strong>Vector collectors</strong>
          <p className="text-muted text-sm">
            One shared collector per Linux Docker Standalone host. Portainer
            checks for rule and replica changes every 15 seconds.
          </p>
        </div>
        <label>
          Docker environment
          <select
            className="form-control"
            value={environment.ID}
            onChange={(e) => select(Number(e.target.value))}
          >
            {environments.map((env) => (
              <option key={env.ID} value={env.ID}>
                {env.Name} · {env.Agent ? 'Agent' : 'Local'}
              </option>
            ))}
          </select>
        </label>
      </div>
      <DockerCollector key={environment.ID} environmentId={environment.ID} />
    </section>
  );
}

function DockerCollector({ environmentId }: { environmentId: number }) {
  const client = useQueryClient();
  const [pending, confirm] = useState<Action>();
  const key = ['vector-collector', environmentId];
  const query = useQuery({
    queryKey: key,
    queryFn: async () =>
      (await axios.get<Status>(url, { params: { environmentId } })).data,
    retry: false,
    cacheTime: 0,
    refetchInterval: pending ? false : 15000,
    refetchOnWindowFocus: false,
  });
  const data = query.data;
  const change = useMutation({
    mutationFn: async (action: Action) => {
      try {
        return (
          await axios.post<Status>(url, null, {
            params: { environmentId, action, hostId: data?.HostID },
            timeout: 95000,
          })
        ).data;
      } catch (e) {
        throw parseAxiosError(e, 'Collector operation failed');
      }
    },
    onSuccess: (state) => {
      client.setQueryData(key, state);
      client.invalidateQueries(['log-runtime', environmentId]);
      client.invalidateQueries(['log-mappings']);
    },
    onSettled: () => {
      confirm(undefined);
      query.refetch();
    },
  });
  if (!data)
    return (
      <p role="status">
        {query.isLoading ? 'Checking Docker…' : 'Cannot contact Docker.'}
      </p>
    );
  const readers = Object.values(data.Readers || {}).reduce(
    (total, n) => total + n,
    0
  );
  const available: Action[] = [];
  if (data.HostID && !data.ContainerID && !data.Problem)
    available.push('install');
  if (data.ContainerID && data.Missing) available.push('install');
  else if (data.ContainerID) {
    if (data.Paused && !data.Running) available.push('start', 'remove');
    else available.push('sync', 'stop');
  }
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <span className={styles.badge}>
          {data.Missing
            ? 'Missing'
            : data.Problem && !data.Running
              ? 'Check collector'
              : data.Running
                ? 'Running'
                : data.Paused
                  ? 'Paused'
                  : data.ContainerID
                    ? 'Stopped'
                    : 'Not installed'}
        </span>
        <strong>Vector 0.63.0</strong>
        {data.Running && <span>{readers} configured replica routes</span>}
        {data.Applied > 0 && (
          <span className="text-muted text-sm">
            Last applied · {new Date(data.Applied * 1000).toLocaleString()}
          </span>
        )}
      </div>
      {data.ContainerID && (
        <div className="text-sm" role="status">
          {data.HotReload ? 'Hot reload' : 'Restart on change'} · Configuration{' '}
          {data.PendingStop ? 'Pending stop' : data.SyncState || 'Unverified'} ·
          Applied revision {data.AppliedRevision || 0} of{' '}
          {data.DesiredRevision || 0} · Delivery unknown
          {data.LastVerified > 0 && (
            <div>
              Last verified ·{' '}
              {new Date(data.LastVerified * 1000).toLocaleString()}
            </div>
          )}
        </div>
      )}
      {data.PendingStop && (
        <p role="alert">
          A stop is awaiting confirmation. Previous rules may still export logs.
        </p>
      )}
      {data.PendingCapacity > 0 && (
        <p role="alert">
          {data.PendingCapacity} replica routes waiting for capacity
        </p>
      )}
      {data.HostID && (
        <div className="break-all text-sm">
          Docker host · <code>{data.HostID}</code>
          {data.ContainerID && (
            <>
              {' '}
              · portainer-vector · <code>{data.ContainerID.slice(0, 12)}</code>
            </>
          )}
        </div>
      )}
      {data.Volume && (
        <div className="break-all text-sm">
          Host exports · <code>{data.Volume}</code> mounted at{' '}
          <code>/exports</code>. Monitor free space on this host.
        </div>
      )}
      {data.Problem && <p role="alert">{data.Problem}</p>}
      <div className="flex flex-wrap gap-2">
        {available.map((a) => (
          <button
            type="button"
            key={a}
            disabled={change.isLoading || !!pending}
            className={
              a === 'install' || a === 'start'
                ? 'btn btn-primary'
                : 'btn btn-default'
            }
            onClick={() => confirm(a)}
          >
            {actions[a]}
          </button>
        ))}
        <button
          type="button"
          className="btn btn-link"
          disabled={!!pending || query.isFetching}
          onClick={() => query.refetch()}
        >
          Refresh
        </button>
      </div>
      {pending && (
        <div className={styles.estimate}>
          <p>
            {pending === 'install'
              ? 'Vector will have privileged access to the Docker API through the socket and will restart with Docker. Only approved rules collect logs.'
              : pending === 'remove'
                ? 'Remove the stopped container and keep its volumes. A new installation will use new volumes.'
                : pending === 'stop'
                  ? 'Pause log delivery for every stack on this host. Missed events will not be replayed.'
                  : pending === 'sync'
                    ? 'Apply the latest rules and wait for Vector to confirm. Collectors without hot reload will restart and may miss events.'
                    : 'Resume continuous delivery for all enabled rules on this host.'}
          </p>
          <button
            type="button"
            className="btn btn-primary"
            disabled={change.isLoading}
            onClick={() => change.mutate(pending)}
          >
            {change.isLoading ? 'Applying…' : 'Confirm'}
          </button>
          <button
            type="button"
            className="btn btn-link"
            disabled={change.isLoading}
            onClick={() => confirm(undefined)}
          >
            Cancel
          </button>
        </div>
      )}
      {change.isError && <p role="alert">{(change.error as Error).message}</p>}
    </>
  );
}
