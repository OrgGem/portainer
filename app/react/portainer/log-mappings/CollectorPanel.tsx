import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import type {
  LogCollectorActionData,
  LogCollectorResponse,
  LogexportCollectorStorage,
} from '@api/types.gen';
import { logCollector, logCollectorAction } from '@api/sdk.gen';

import {
  ContainerSettings,
  type ContainerOptions,
  SettingsSummary,
  settingsError,
} from '@/react/portainer/managed-containers/ContainerSettings';
import { parseAxiosError } from '@/portainer/services/axios/axios';

import { DailySchedules } from './DailyFiles';
import { DeliveryPanel } from './DeliveryPanel';
import { ExternalMounts, ExternalVectorSetup } from './ExternalVector';
import { Environment } from './format';
import styles from './Logs.module.css';

const actions = {
  configure: 'Save container settings',
  upgrade: 'Upgrade to 0.63.0',
  downgrade: 'Downgrade to 0.62.0',
  'change-image': 'Change image',
  preflight: 'Check migration',
  migrate: 'Switch to Vector',
  accept: 'Confirm output',
  return: 'Schedule return to built-in writer',
  revert: 'Return to built-in writer',
  install: 'Install Vector',
  start: 'Start Vector',
  stop: 'Stop Vector',
  sync: 'Sync configuration',
  remove: 'Remove collector',
  disconnect: 'Disconnect Vector',
};
type Action = Exclude<
  LogCollectorActionData['query']['action'],
  'check-external' | 'connect'
>;
type PendingAction = Action | 'change-image';

const confirmation: Record<PendingAction, string> = {
  configure:
    'Replace the paused Vector container with these settings. Managed volumes stay on this host. After verification, use Start Vector to resume.',
  upgrade:
    'Replace the paused collector with Vector 0.63.0. Verify all pending exports have drained. The volumes stay on this host and the new collector stays paused.',
  downgrade:
    'Replace the paused collector with Vector 0.62.0. Verify all pending exports have drained. The volumes stay on this host and the new collector stays paused.',
  'change-image':
    'Replace the paused collector with the selected Vector image. Verify all pending exports have drained. The volumes stay on this host and the new collector stays paused.',
  preflight: 'Check storage and active rules.',
  migrate:
    'Grant Vector Docker socket access. Recheck the Host directory, drain the built-in writer and start collecting on the same path. Missing rows are recovered from retained Docker history into hourly replay files. Verify both live and replay files before confirming.',
  accept:
    'Confirm that you verified the output files, permissions and event IDs on this host.',
  return:
    'Set a shared cutoff, stop Vector after it confirms the change, and resume from Docker history at that cutoff. Keep the source containers running.',
  revert:
    'Remove the stopped collector and resume approved rules with the built-in writer. Events during the pause are not replayed.',
  install:
    'Vector will have privileged access to the Docker API through the socket and will restart with Docker. Only approved rules collect logs.',
  remove:
    'Remove the stopped container and keep its volumes. A new installation will use new volumes.',
  stop: 'Pause log delivery for every stack on this host. Missed events will not be replayed.',
  sync: 'Apply the latest rules and wait for Vector to confirm. Collectors without hot reload will restart and may miss events.',
  start: 'Resume continuous delivery for all enabled rules on this host.',
  disconnect:
    'Release the collector registration. The container, mounts and idle configuration will stay on the Docker host.',
};

const externalActions = {
  ...actions,
  stop: 'Pause log routes',
  start: 'Resume log routes',
};

const externalConfirmation = {
  ...confirmation,
  stop: 'Apply an idle configuration to pause all Portainer log routes on this host. The container keeps running. Events during the pause are not replayed.',
  start: 'Reload Vector with the currently approved log routes.',
  sync: 'Apply the latest configuration and wait for Vector to confirm the reload. The container keeps running.',
};

function externalControls(
  data: LogCollectorResponse & { DailyWorkers?: Record<string, unknown> }
): PendingAction[] {
  if (data.Offline) return [];
  const blockingRules = data.Missing
    ? data.BlockingRules?.filter((id) => !data.StoppingRules?.includes(id))
    : data.BlockingRules;
  const idle =
    !blockingRules?.length && !Object.keys(data.DailyWorkers || {}).length;
  if (data.Missing) return idle ? ['disconnect'] : [];
  if (!data.Running) return [];
  const controls: PendingAction[] = ['sync'];
  if (!data.Paused) controls.push('stop');
  else if (data.SyncState === 'Paused' && !data.PendingStop && !data.Problem)
    controls.push('start');
  if (
    idle &&
    !data.PendingStop &&
    !data.ActiveRoutes?.length &&
    !data.PendingRoutes?.length &&
    !data.Problem &&
    data.AppliedRevision &&
    data.AppliedRevision === data.DesiredRevision &&
    (data.SyncState === 'Paused' || data.SyncState === 'Synced')
  ) {
    controls.push('disconnect');
  }
  return controls;
}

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
                {env.Name} ·{' '}
                {env.Edge ? 'Edge Agent' : env.Agent ? 'Agent' : 'Local'}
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
  const [check, setCheck] = useState<LogCollectorResponse>();
  const [pending, confirm] = useState<PendingAction>();
  const [setupExternal, setSetupExternal] = useState(false);
  const [selectedImage, setSelectedImage] = useState('');
  const [runtime, setRuntime] = useState<ContainerOptions>();
  const trimmedImage = selectedImage.trim();
  const imageInvalid =
    trimmedImage !== '' &&
    (trimmedImage.length > 512 ||
      trimmedImage.includes('://') ||
      !/^[^\s-][!-~]*$/.test(trimmedImage));
  function handleImageChange(next: string) {
    setSelectedImage(next);
    setCheck(undefined);
  }
  const key = ['vector-collector', environmentId];
  const query = useQuery({
    queryKey: key,
    queryFn: async () =>
      (await logCollector({ query: { environmentId } })).data,
    retry: false,
    cacheTime: 0,
    refetchInterval: pending ? false : 15000,
    refetchOnWindowFocus: false,
  });
  const data = query.data;
  function updated(next: LogCollectorResponse) {
    setSetupExternal(false);
    client.setQueryData(key, next);
    client.invalidateQueries(['log-runtime', environmentId]);
    client.invalidateQueries(['log-elasticsearch', environmentId]);
    client.invalidateQueries(['log-mappings']);
  }
  const change = useMutation({
    mutationFn: async (action: PendingAction) => {
      try {
        if (!data?.HostID) throw new Error('Select a Docker host');
        const apiAction: Action =
          action === 'change-image' ? 'upgrade' : action;
        const sendImage =
          action === 'install' ||
          action === 'preflight' ||
          action === 'migrate' ||
          action === 'change-image';
        return (
          await logCollectorAction({
            body:
              action === 'install' ||
              action === 'migrate' ||
              action === 'preflight' ||
              action === 'configure'
                ? (runtime ??
                  (action === 'configure' ? (data.Runtime ?? {}) : undefined))
                : undefined,
            query: {
              environmentId,
              action: apiAction,
              hostId: data.HostID,
              containerId:
                data.External ||
                action === 'configure' ||
                action === 'upgrade' ||
                action === 'downgrade' ||
                action === 'change-image'
                  ? data.ContainerID
                  : undefined,
              image: sendImage ? trimmedImage || undefined : undefined,
            },
            timeout: 95000,
          })
        ).data;
      } catch (e) {
        throw parseAxiosError(e, 'Collector operation failed');
      }
    },
    onSuccess: (state, action) => {
      setCheck(action === 'preflight' ? state : undefined);
      if (action === 'preflight') return;
      setRuntime(undefined);
      if (
        action === 'install' ||
        action === 'migrate' ||
        action === 'change-image'
      ) {
        setSelectedImage('');
      }
      updated(state);
    },
    onSettled: () => {
      confirm(undefined);
      query.refetch();
    },
  });
  if (!data || query.isError)
    return (
      <p role="status">
        {query.isLoading ? 'Checking Docker…' : 'Cannot contact Docker.'}
      </p>
    );
  const canConnect =
    !!data.HostID && !data.ContainerID && !data.Offline && !data.LocalPilot;
  if (canConnect && setupExternal && data.HostID) {
    return (
      <ExternalVectorSetup
        key={data.HostID}
        environmentId={environmentId}
        hostId={data.HostID}
        cancel={() => setSetupExternal(false)}
        refresh={(next) => {
          if (next) updated(next);
          query.refetch();
        }}
      />
    );
  }
  const external = data.External;
  const readers = Object.values(data.Readers || {}).reduce(
    (total, n) => total + n,
    0
  );
  const inactiveRules =
    data.Running &&
    data.SyncState === 'Synced' &&
    !data.PendingStop &&
    !data.Offline
      ? (data.BlockingRules || []).filter((id) => !data.Readers?.[id])
      : [];
  const report =
    data.LocalPilot && check?.HostID === data.HostID
      ? check?.Preflight
      : undefined;
  const available: PendingAction[] = [];
  const canPickInstallImage = Boolean(
    (data.HostID && !data.ContainerID && !data.Problem) ||
    (!external && data.ContainerID && data.Missing && !data.ImageChange)
  );
  if (data.HostID && !data.ContainerID && !data.Problem) {
    if (data.LocalPilot) {
      available.push('preflight');
      if (report && report.Blockers?.length === 0) available.push('migrate');
    } else available.push('install');
  }
  if (external) {
    available.push(...externalControls(data));
  } else if (data.ImageChange) {
    // The server resolves interrupted image maintenance on reconciliation.
  } else if (data.ContainerID && data.Missing) available.push('install');
  else if (data.ContainerID) {
    if (data.Paused && !data.Running && data.SyncState === 'Paused') {
      if (!data.Problem) available.push('start');
      if (data.LocalExportRoot) {
        if (!data.Problem) available.push('revert');
      } else if (!data.BlockingRules?.length) {
        if (
          !data.Offline &&
          !data.PendingStop &&
          !data.Migration &&
          !readers &&
          !data.ActiveRoutes?.length &&
          !data.PendingRoutes?.length &&
          data.AppliedRevision &&
          data.AppliedRevision === data.DesiredRevision
        ) {
          if (!data.Problem) {
            if (data.ImageVersion === '0.62.0') available.push('upgrade');
            if (data.ImageVersion === '0.63.0') available.push('downgrade');
            available.push('change-image');
          }
          available.push('configure');
        }
        available.push('remove');
      }
    } else {
      if (
        data.LocalExportRoot &&
        data.ReplayState === 'Completed' &&
        !data.ReturnAt &&
        data.SyncState === 'Synced' &&
        data.Running &&
        !data.QuotaSuspended &&
        !data.PendingCapacity &&
        !data.PendingStop &&
        !data.Problem
      ) {
        if (data.Migration === 'Review') available.push('accept');
        available.push('return');
      }
      if (!data.Offline) available.push('sync');
      available.push('stop');
    }
  }
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <span className={styles.badge}>
          {data.Offline
            ? 'Offline'
            : data.Missing
              ? 'Missing'
              : data.Problem && !data.Running
                ? 'Check collector'
                : external && data.Paused && data.SyncState === 'Paused'
                  ? 'Routes paused'
                  : data.Running
                    ? 'Running'
                    : data.Paused
                      ? 'Paused'
                      : data.ContainerID
                        ? 'Stopped'
                        : 'Not installed'}
        </span>
        <strong>
          {external
            ? `External Vector · ${external.Name}`
            : `Vector ${data.ImageVersion || (data.ContainerID ? '' : '0.63.0')}`}
        </strong>
        {canConnect && (
          <button
            type="button"
            className="btn btn-default"
            disabled={change.isLoading || !!pending}
            onClick={() => {
              change.reset();
              setSetupExternal(true);
            }}
          >
            Connect external Vector
          </button>
        )}
        {data.Running && <span>{readers} configured replica routes</span>}
        {!!data.Applied && (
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
          {data.DesiredRevision || 0}
          {!!data.LastVerified && (
            <div>
              Last verified ·{' '}
              {new Date(data.LastVerified * 1000).toLocaleString()}
            </div>
          )}
        </div>
      )}
      {inactiveRules.length > 0 && (
        <div role="alert">
          Configuration applied. The following rules have no active readers.
          Check running replicas and source permissions.
          <ul>
            {inactiveRules.map((id) => (
              <li key={id}>
                <code>{id}</code>
              </li>
            ))}
          </ul>
        </div>
      )}
      {!!data.BlockingRules?.length && (
        <details>
          <summary>
            {data.BlockingRules.length} rules blocking{' '}
            {external ? 'disconnect' : 'removal'}
          </summary>
          <ul>
            {data.BlockingRules.map((id) => (
              <li key={id}>
                <code>{id}</code>
              </li>
            ))}
          </ul>
        </details>
      )}
      {data.Request?.ID && (
        <div className="text-sm">
          Latest routing request · <code>{data.Request.ID}</code> · Revision{' '}
          {data.Request.Revision}
        </div>
      )}
      {data.Offline && (
        <p role="alert">
          Unable to reach Docker. The last confirmed configuration may still be
          exporting logs.
        </p>
      )}
      {data.PendingStop && (
        <p role="alert">
          A stop is awaiting confirmation. Previous rules may still export logs.
        </p>
      )}
      {!!data.PendingCapacity && (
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
              · {external?.ContainerName ?? 'portainer-vector'} ·{' '}
              <code>{data.ContainerID.slice(0, 12)}</code>
            </>
          )}
          {data.InstalledImage && (
            <div>
              Image · <code>{data.InstalledImage}</code>
            </div>
          )}
        </div>
      )}
      {external && (
        <>
          <ExternalMounts collector={external} />
          <p className="text-sm">
            Portainer controls <code>/config/managed.json</code> and reloads
            Vector. Manage the container and its mounts on the Docker host. Stop
            all rules and daily schedules and remove any Elasticsearch API key
            before disconnecting.
          </p>
        </>
      )}
      {data.LocalPilot && (
        <p>
          Check the shared export directory, available space and enabled rules
          before switching the Local writer.
        </p>
      )}
      {report && (
        <div className={styles.estimate}>
          <strong>Local migration checks</strong>
          <div>
            {report.Enabled} of {report.Rules} rules enabled · {report.Routes}{' '}
            replica routes · {report.Destinations} destinations ·{' '}
            {report.Policies} retention policies · {report.Archives} archive
            writers
          </div>
          <div>
            {Math.floor((report.RemainingBytes ?? 0) / 1048576)} MiB available ·{' '}
            {Math.floor((report.LimitBytes ?? 0) / 1048576)} MiB quota
          </div>
          {report.Blockers?.map((reason) => (
            <p role="alert" key={reason}>
              {reason}
            </p>
          ))}
          {report.Blockers?.length === 0 && (
            <div role="status">
              Checks passed. The built-in writer is still active.
            </div>
          )}
        </div>
      )}
      {data.Migration && (
        <div>
          Local migration · {data.Migration}
          {!!data.CutoverAt && (
            <div className="text-sm">
              Switch boundary · {new Date(data.CutoverAt / 1e6).toISOString()}{' '}
              {data.LastLegacyEvent ? (
                <>
                  · Last event from the built-in writer ·{' '}
                  {new Date(data.LastLegacyEvent / 1e6).toISOString()}
                </>
              ) : null}
            </div>
          )}
          {data.ReplayState === 'Completed' ? (
            <div role="status">
              Docker replay completed · {data.ReplayRows || 0} rows recovered.
              Include hourly .replay- files when reading Host logs.
            </div>
          ) : (
            <p role="alert">
              Docker replay {data.ReplayState || 'not verified'}. Compare
              retained history with Host files using Export now. Confirmation
              requires a completed replay.
            </p>
          )}
          {data.Migration === 'Review' && (
            <p>
              Check event IDs and timestamps across all files before confirming.
              To switch back without a manual pause, schedule a return.
            </p>
          )}
        </div>
      )}
      {data.ContainerID &&
        data.Running &&
        !data.Offline &&
        !data.PendingStop &&
        data.SyncState === 'Synced' && (
          <DeliveryPanel
            key={data.ContainerID}
            environmentId={environmentId}
            containerId={data.ContainerID}
            hostWorker={!!data.Storage?.HostWorker}
          />
        )}
      {data.Storage && <StoragePolicy policy={data.Storage} />}
      {data.QuotaSuspended && (
        <p role="alert">
          Host routes are suspended. Check the shared export directory, quota
          and free space.
        </p>
      )}
      <DailySchedules environmentId={environmentId} collector={data} />
      {!external && data.Volume && (
        <div className="break-all text-sm">
          Host exports · <code>{data.LocalExportRoot || data.Volume}</code>{' '}
          mounted at <code>/exports</code>. Monitor free space on this host.
        </div>
      )}
      {data.ImageChange && (
        <p role="status">
          Reconciling image maintenance. Keep both containers until Portainer
          verifies ownership.
        </p>
      )}
      {data.Problem && <p role="alert">{data.Problem}</p>}
      {canPickInstallImage && (
        <VectorImageSelector
          availableImages={data.AvailableImages || []}
          value={selectedImage}
          invalid={imageInvalid}
          disabled={change.isLoading || !!pending}
          reuseImage={
            data.ContainerID && data.Missing ? data.InstalledImage : undefined
          }
          onChange={handleImageChange}
        />
      )}
      {canPickInstallImage || available.includes('configure') ? (
        <>
          <ContainerSettings
            service="Vector"
            environmentId={environmentId}
            value={runtime ?? data.Runtime}
            disabled={change.isLoading || !!pending}
            onChange={(next) => {
              setCheck(undefined);
              setRuntime(next);
            }}
          />
          {runtime && (
            <button
              className="btn btn-link"
              type="button"
              disabled={change.isLoading || !!pending}
              onClick={() => {
                setRuntime(undefined);
                setCheck(undefined);
              }}
            >
              Discard container changes
            </button>
          )}
        </>
      ) : (
        !external &&
        data.ContainerID && (
          <>
            <SettingsSummary options={data.Runtime} />
            {!data.LocalExportRoot && (
              <p className="text-sm">
                To change container settings, stop all rules, sync the idle
                configuration and pause Vector.
              </p>
            )}
          </>
        )
      )}
      <div className="flex flex-wrap gap-2">
        {available.map((a) => (
          <button
            type="button"
            key={a}
            disabled={
              change.isLoading ||
              !!pending ||
              (a === 'configure' && !runtime && !data.Problem) ||
              (!external &&
                !!runtime &&
                available.includes('configure') &&
                a !== 'configure') ||
              (!external && !!runtime && !!settingsError(runtime)) ||
              ((a === 'install' || a === 'preflight' || a === 'migrate') &&
                imageInvalid)
            }
            className={
              a === 'install' || a === 'start'
                ? 'btn btn-primary'
                : 'btn btn-default'
            }
            onClick={() => {
              if (a === 'preflight') {
                setCheck(undefined);
                change.mutate(a);
              } else {
                if (a === 'change-image') setSelectedImage('');
                confirm(a);
              }
            }}
          >
            {external ? externalActions[a] : actions[a]}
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
      {pending && available.includes(pending) && (
        <div className={styles.estimate}>
          {data.Missing && pending === 'disconnect' ? (
            <p role="alert">
              Disconnect the missing collector? Remove stale managed.json and
              Elasticsearch key files from the original mounts before reuse.
            </p>
          ) : (
            <p>
              {external ? externalConfirmation[pending] : confirmation[pending]}
            </p>
          )}
          {(pending === 'install' || pending === 'migrate') && (
            <p className="break-all text-sm">
              Image ·{' '}
              <code>
                {trimmedImage ||
                  (pending === 'install' &&
                  data.ContainerID &&
                  data.Missing &&
                  data.InstalledImage
                    ? data.InstalledImage
                    : 'Default (timberio/vector 0.63.0-alpine)')}
              </code>
            </p>
          )}
          {pending === 'change-image' && (
            <VectorImageSelector
              availableImages={data.AvailableImages || []}
              value={selectedImage}
              invalid={imageInvalid}
              disabled={change.isLoading}
              required
              currentImage={data.InstalledImage}
              onChange={handleImageChange}
            />
          )}
          {(pending === 'configure' ||
            pending === 'upgrade' ||
            pending === 'downgrade' ||
            pending === 'change-image') &&
            data.Storage?.HostWorker && (
              <p role="alert">
                Stop the storage worker service first. Bind it to the new
                container ID after replacement, before enabling exports.
              </p>
            )}
          <button
            type="button"
            className="btn btn-primary"
            disabled={
              change.isLoading ||
              ((pending === 'install' ||
                pending === 'migrate' ||
                pending === 'change-image') &&
                imageInvalid) ||
              (pending === 'change-image' &&
                (!trimmedImage || trimmedImage === data.InstalledImage))
            }
            onClick={() => change.mutate(pending)}
          >
            {change.isLoading ? 'Applying…' : 'Confirm'}
          </button>
          <button
            type="button"
            className="btn btn-link"
            disabled={change.isLoading}
            onClick={() => {
              if (pending === 'change-image') setSelectedImage('');
              confirm(undefined);
            }}
          >
            Cancel
          </button>
        </div>
      )}
      {change.isError && <p role="alert">{(change.error as Error).message}</p>}
    </>
  );
}

function VectorImageSelector({
  availableImages,
  value,
  invalid,
  disabled,
  required,
  currentImage,
  reuseImage,
  onChange,
}: {
  availableImages: string[];
  value: string;
  invalid: boolean;
  disabled: boolean;
  required?: boolean;
  currentImage?: string;
  reuseImage?: string;
  onChange: (value: string) => void;
}) {
  const trimmed = value.trim();
  const sameAsCurrent = Boolean(
    required && currentImage && trimmed === currentImage
  );
  return (
    <div className="space-y-2">
      {availableImages.length > 0 && (
        <label className="block max-w-xl">
          Local Vector images
          <select
            aria-label="Local Vector image"
            className="form-control"
            disabled={disabled}
            value={availableImages.includes(trimmed) ? trimmed : ''}
            onChange={(e) => onChange(e.target.value)}
          >
            <option value="">
              {required
                ? 'Choose a local Vector image or enter below'
                : reuseImage
                  ? 'Reuse previous image or enter custom below'
                  : 'Default or enter custom image below'}
            </option>
            {availableImages.map((img) => (
              <option key={img} value={img}>
                {img}
              </option>
            ))}
          </select>
        </label>
      )}
      <label className="block max-w-xl">
        Vector image
        <input
          type="text"
          aria-label="Vector image"
          className="form-control"
          disabled={disabled}
          placeholder={
            required
              ? 'e.g. registry.example.com/vector:0.63.0-alpine'
              : reuseImage
                ? `Leave empty to reuse ${reuseImage} or enter registry/repo:tag`
                : 'Leave empty for default (0.63.0-alpine) or enter registry/repo:tag'
          }
          value={value}
          onChange={(e) => onChange(e.target.value)}
        />
      </label>
      <p className="text-muted text-sm">
        Choose a local image containing &quot;vector&quot; or enter an image
        reference to pull and install (requires /bin/sh, e.g. alpine variant).
      </p>
      {invalid && (
        <p role="alert">
          Enter a valid Docker image reference without spaces or URL scheme.
        </p>
      )}
      {sameAsCurrent && (
        <p role="alert">Select a different image from the current collector.</p>
      )}
    </div>
  );
}

function StoragePolicy({ policy }: { policy: LogexportCollectorStorage }) {
  return (
    <div className="text-sm">
      <strong>Buffer per active rule</strong>
      <ul>
        {(['Host', 'S3', 'Loki', 'Elasticsearch'] as const).map((kind) => {
          const queue = policy[kind];
          if (!queue) return null;
          return (
            <li key={kind}>
              {kind} ·{' '}
              {queue.DiskMiB ? `${queue.DiskMiB} MiB on disk` : 'Memory'} ·{' '}
              {queue.WhenFull === 'drop_newest'
                ? 'Drop new events when full'
                : 'Block when full'}
            </li>
          );
        })}
      </ul>
      {policy.HostWorker && (
        <p>
          Run the storage worker on this Docker host before enabling Host
          exports. Check its quota and retention policy on the host.
        </p>
      )}
      <p>
        A full blocking buffer can delay other destinations. Stopping a rule
        leaves unsent disk data on this host.
      </p>
    </div>
  );
}
