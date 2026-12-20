import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';

import { logCollectorAction } from '@api/sdk.gen';
import type {
  LogCollectorResponse,
  LogexportExternalCollector,
} from '@api/types.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';
import { useContainers } from '@/react/docker/containers/queries/useContainers';
import type { ContainerListViewModel } from '@/react/docker/containers/types';

import { useCopy } from '@@/buttons/CopyButton/useCopy';

import styles from './Logs.module.css';

const bootstrap =
  '{"data_dir":"/var/lib/vector","timezone":"UTC","sources":{"init":{"type":"internal_metrics"}},"sinks":{"idle":{"type":"blackhole","inputs":["init"]}}}';

const mounts = [
  ['Config', '/config'],
  ['Data', '/var/lib/vector'],
  ['Exports', '/exports'],
] as const;

function discoveredMounts(container: ContainerListViewModel) {
  const result: LogexportExternalCollector = {};
  for (const [key, path] of mounts) {
    const m = container.Mounts?.find((item) => item.Destination === path);
    if (m) {
      result[key] = {
        Type: m.Type,
        Source: m.Type === 'volume' ? m.Name : m.Source,
        ReadOnly: !m.RW,
      };
    }
  }
  return result;
}

export function ExternalMounts({
  collector,
}: {
  collector: LogexportExternalCollector;
}) {
  return (
    <div className={styles.usage}>
      {mounts.map(([key, path]) => {
        const mount = collector[key];
        return (
          <div key={key} className="min-w-0 break-all">
            <strong>{path}</strong>
            {mount?.Source ? (
              <>
                <code>{mount.Source}</code>
                <div className="text-sm">
                  {mount.Type === 'volume' ? 'Volume' : 'Host bind'} ·{' '}
                  {mount.ReadOnly ? 'Read only' : 'Read and write'}
                </div>
              </>
            ) : (
              <span>Mount missing</span>
            )}
          </div>
        );
      })}
    </div>
  );
}

function Preparation() {
  const { handleCopy, copiedSuccessfully } = useCopy(bootstrap);
  return (
    <details>
      <summary className={styles.toggle}>Prepare an external Vector</summary>
      <ol className="my-3 space-y-2">
        <li>
          Use a trusted image with <code>/bin/sh</code>, <code>vector</code> and
          access to <code>/var/run/docker.sock</code>. Run Vector as UID 0
          inside a private container PID namespace. Vector can run alongside
          Portainer Agent in the same container or in its own container.
        </li>
        <li>
          Mount separate volumes or host directories at <code>/config</code>,{' '}
          <code>/var/lib/vector</code> and <code>/exports</code>. The data and
          export mounts must be writable. If a Host storage worker handles
          exports, mount <code>/exports</code> read-only.
        </li>
        <li>
          Save this idle configuration in a dedicated{' '}
          <code>/config/managed.json</code>. Back up existing configurations
          before changing how Vector starts.
          <div className="my-2 flex flex-wrap items-center gap-2">
            <code className="break-all">{bootstrap}</code>
            <button
              type="button"
              className="btn btn-default btn-xs"
              onClick={handleCopy}
            >
              {copiedSuccessfully ? 'Copied' : 'Copy idle configuration'}
            </button>
          </div>
        </li>
        <li>
          Start Vector with <code>vector --config /config/managed.json</code>.
          Disable automatic config watching. Keep other pipelines in separate
          files outside <code>/config</code> and load each with its own{' '}
          <code>--config</code> flag.
        </li>
      </ol>
    </details>
  );
}

export function ExternalVectorSetup({
  environmentId,
  hostId,
  cancel,
  refresh,
}: {
  environmentId: number;
  hostId: string;
  cancel: () => void;
  refresh: (next?: LogCollectorResponse) => void;
}) {
  const [name, setName] = useState('');
  const [containerId, select] = useState('');
  const containers = useContainers(environmentId, {
    all: false,
    enabled: true,
    select: (items) =>
      items
        .filter(
          (c) =>
            c.State === 'running' &&
            !c.Labels?.['io.portainer.log-export.helper'] &&
            !c.Labels?.['io.portainer.log-export.environment']
        )
        .sort((a, b) =>
          (a.Names?.[0] ?? a.Id).localeCompare(b.Names?.[0] ?? b.Id)
        ),
  });
  const selected = containers.data?.find((c) => c.Id === containerId);
  const action = useMutation({
    mutationFn: async (fileSHA?: string) => {
      try {
        const { data } = await logCollectorAction({
          query: {
            action: fileSHA ? 'connect' : 'check-external',
            environmentId,
            hostId,
            containerId,
          },
          body: { Name: name.trim(), FileSHA: fileSHA },
          timeout: 95000,
        });
        if (
          data.HostID !== hostId ||
          data.ContainerID !== containerId ||
          !data.External ||
          !data.FileSHA
        ) {
          throw new Error(
            'Check the selected host and Vector container again.'
          );
        }
        return data;
      } catch (error) {
        throw parseAxiosError(error, 'Unable to verify external Vector');
      }
    },
    onSettled: (next, _, fileSHA) => {
      // A connection may have been registered before the first reload failed.
      if (fileSHA) refresh(next);
    },
  });
  const verified =
    selected && !containers.isError && action.data?.ContainerID === containerId
      ? action.data
      : undefined;
  const busy = action.isLoading;
  return (
    <section className="min-w-0 space-y-4" aria-label="Connect external Vector">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong>Connect external Vector</strong>
        <button
          type="button"
          className="btn btn-link"
          disabled={busy}
          onClick={cancel}
        >
          Back to managed Vector
        </button>
      </div>
      <p>
        Portainer manages log mappings and reloads Vector on Docker host{' '}
        <code className="break-all">{hostId}</code>. You manage the container,
        its image and mounts.
      </p>
      <Preparation />
      <fieldset
        className="flex min-w-0 flex-wrap items-end gap-3"
        disabled={busy}
      >
        <legend className="sr-only">External collector settings</legend>
        <label className="min-w-0 flex-1">
          Vector container
          <select
            className="form-control"
            value={containerId}
            onChange={(e) => {
              action.reset();
              select(e.target.value);
            }}
          >
            <option value="">
              {containers.isLoading
                ? 'Loading containers…'
                : 'Select a running container'}
            </option>
            {containerId && !selected && (
              <option value={containerId} disabled>
                Container unavailable
              </option>
            )}
            {containers.data?.map((container) => (
              <option key={container.Id} value={container.Id}>
                {container.Names?.[0] || container.Id} · {container.Image} ·{' '}
                {container.Id.slice(0, 12)}
              </option>
            ))}
          </select>
        </label>
        <label>
          Connection name
          <input
            className="form-control"
            placeholder="Production logs"
            maxLength={64}
            value={name}
            onChange={(e) => {
              action.reset();
              setName(e.target.value);
            }}
          />
        </label>
        <button
          type="button"
          className="btn btn-default"
          disabled={containers.isFetching}
          onClick={() => {
            action.reset();
            containers.refetch();
          }}
        >
          Refresh containers
        </button>
      </fieldset>
      {containers.isError ? (
        <p role="alert">
          Unable to list containers. Check the environment and refresh.
        </p>
      ) : (
        containers.data?.length === 0 && <p>No running containers available.</p>
      )}
      {selected && (
        <>
          <div className="break-all text-sm">
            {selected.Names?.[0] || selected.Id} · <code>{selected.Id}</code>
          </div>
          <ExternalMounts
            collector={verified?.External ?? discoveredMounts(selected)}
          />
        </>
      )}
      <div className="flex flex-wrap items-center gap-3">
        <button
          type="button"
          className="btn btn-default"
          disabled={
            !selected ||
            !name.trim() ||
            busy ||
            containers.isError ||
            containers.isFetching
          }
          onClick={() => action.mutate(undefined)}
        >
          {busy && !action.variables ? 'Checking…' : 'Check connection'}
        </button>
        <span className="text-muted text-sm">
          Checks the process, mounts and idle configuration without applying
          changes.
        </span>
      </div>
      {verified && (
        <div className={styles.estimate}>
          <strong role="status">Connection checks passed</strong>
          <p>
            Connect {verified.External?.Name} to replace the idle configuration
            in <code>/config/managed.json</code> and apply approved rules.
            Portainer will wait for Vector to confirm the reload.
          </p>
          <button
            type="button"
            className="btn btn-primary"
            disabled={busy || containers.isFetching}
            onClick={() => action.mutate(verified.FileSHA)}
          >
            Connect Vector
          </button>
        </div>
      )}
      {busy && action.variables && (
        <p role="status">Connecting and waiting for Vector confirmation…</p>
      )}
      {action.isError && <p role="alert">{(action.error as Error).message}</p>}
    </section>
  );
}
