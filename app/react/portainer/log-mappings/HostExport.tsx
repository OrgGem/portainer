import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';

import { logRuntime, logExportNow } from '@api/sdk.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';

import { Rule, Source, Config } from './format';

interface Counters {
  Rows: number;
  Dropped: number;
  Filtered?: number;
  Bytes: number;
  LastPath: string;
  Problem: string;
}
interface Status {
  ReviewFrom?: number;
  ReviewUntil?: number;
  Agent?: boolean;
  Managed?: boolean;
  SyncState?: string;
  PendingStop?: boolean;
  HostReady: boolean;
  S3Ready?: boolean;
  QueueLimit?: number;
  BufferLimit: number;
  BufferBytes: number;
  Suspended: boolean;
  VectorRunning: boolean;
  Readers: number;
  Live: Counters;
  Job: Counters & { ID: string; State: string };
}
function localTime(minutesAgo: number, base = Date.now()) {
  const now = new Date(base);
  return new Date(
    now.getTime() - (now.getTimezoneOffset() + minutesAgo) * 60000
  )
    .toISOString()
    .slice(0, 19);
}
export function HostExport({
  environmentId,
  rule,
  source,
  config,
  managed,
  editLocked,
  sharedHost,
  dirty,
  toggle,
}: {
  environmentId: number;
  rule: Rule;
  source: Source;
  config: Config;
  managed?: boolean;
  editLocked?: boolean;
  sharedHost?: boolean;
  dirty: boolean;
  toggle: (action: string) => void;
}) {
  const params = { environmentId, ruleId: rule.ID };
  const running = !!rule.EnabledBy;
  const query = useQuery({
    queryKey: ['log-runtime', environmentId, rule.ID, config.Version],
    queryFn: async () => (await logRuntime({ query: params })).data as Status,
    retry: false,
    cacheTime: 0,
    refetchInterval: 4000,
  });
  const { Service, DestinationID, Format } = rule.Definition;
  const replicas = source.Containers.filter((c) =>
    Service
      ? c.Service === Service
      : !config.Rules.some(
          (r) =>
            r.SourceID === source.ID &&
            r.Definition.DestinationID === DestinationID &&
            r.Definition.Service !== '' &&
            r.Definition.Service === c.Service
        )
  );
  const [replica, setReplica] = useState(replicas[0]?.ID || '');
  const activeReplica = replicas.some((c) => c.ID === replica)
    ? replica
    : replicas[0]?.ID || '';
  const [openedAt] = useState(() => Date.now());
  const [from, setFrom] = useState(() => localTime(60));
  const [until, setUntil] = useState('');
  const [header, setHeader] = useState(true);
  const [array, setArray] = useState(false);
  const isJson = Format.Codec === 'JSONL';
  const delimited = Format.Codec === 'CSV' || Format.Codec === 'TSV';
  const job = useMutation({
    mutationFn: async () => {
      try {
        return (
          await logExportNow({
            query: params,
            body: {
              Version: config.Version,
              ContainerID: activeReplica,
              From: new Date(from).toISOString(),
              Until: (until ? new Date(until) : new Date()).toISOString(),
              Header: delimited && header,
              Array: isJson && array,
            },
          })
        ).data;
      } catch (error) {
        throw parseAxiosError(error, 'Unable to start export');
      }
    },
    onSuccess: () => query.refetch(),
  });
  const state = query.isError ? undefined : query.data;
  const s3 = config.Destinations.some(
    (d) => d.ID === DestinationID && d.Kind === 'S3'
  );
  const storage = s3 ? 'S3' : 'Host';
  const ready = s3 ? state?.S3Ready : state?.HostReady;
  const busy = state?.Job.State === 'Running' || job.isLoading;
  const now = query.dataUpdatedAt || openedAt;
  const fromMs = Date.parse(from);
  const untilMs = until ? Date.parse(until) : now;
  const duration = untilMs - fromMs;
  const invalid =
    !from ||
    !Number.isFinite(fromMs) ||
    !Number.isFinite(untilMs) ||
    duration <= 0 ||
    duration > 86400000 ||
    (!!until && untilMs > now + 60000);
  return (
    <section
      className="space-y-3 rounded-lg border border-solid border-gray-4 p-4"
      aria-label={storage + ' export'}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <strong>
            {storage} export · v{rule.Version}
          </strong>
          <div className="text-muted text-sm">
            {state?.PendingStop
              ? 'Waiting for stop confirmation.'
              : running
                ? 'Continuous export enabled. Stop before editing.'
                : managed
                  ? 'Disabled in settings.'
                  : 'Continuous export is off.'}{' '}
            {dirty && 'Save or reset changes before exporting.'}
          </div>
        </div>
        <button
          type="button"
          className={running ? 'btn btn-danger' : 'btn btn-primary'}
          onClick={() => toggle(running ? 'stop' : 'start')}
          disabled={
            !running && (editLocked || dirty || !ready || state?.PendingStop)
          }
        >
          {running ? 'Stop continuous export' : 'Start continuous export'}
        </button>
      </div>
      {query.isError && (
        <div role="alert">Failed to load collector status.</div>
      )}
      {state && !state.Agent && !state.Managed && !ready && (
        <div role="alert">
          {s3
            ? 'S3 target unavailable. Check the approved destination and stop the rule before relinking.'
            : 'Host storage is unavailable. Check the configured mount and quota.'}
        </div>
      )}
      {state && (state.Managed || state.Agent) && (
        <div className="text-sm">
          {state.PendingStop
            ? 'Pending stop. Previous rules may still export logs.'
            : state.SyncState && state.SyncState !== 'Synced'
              ? state.SyncState
              : state.VectorRunning
                ? 'Vector running on Docker host'
                : 'Install, connect or resume Vector in Log mappings → Collectors.'}
          {running && <> · {state.Readers} active replica routes</>}
          {' · Delivery unknown'}
          {state.Live.Problem && <div role="alert">{state.Live.Problem}</div>}
        </div>
      )}
      {state?.Suspended && (
        <p role="alert">
          Export suspended. Check the collector, running replicas and approved
          target.
        </p>
      )}
      {s3 && state && (
        <div className="text-muted text-sm">
          Gzip · 10 MiB or 5 minutes per batch. Rows sent to Vector may still be
          waiting for upload.
          {running && state.BufferLimit > 0 && (
            <div>
              Disk buffer ·{' '}
              {state.BufferBytes < 0
                ? 'Usage unavailable'
                : (state.BufferBytes / 1048576).toFixed(1) +
                  ' MiB on disk'}{' '}
              · {state.BufferLimit / 1048576} MiB limit for this activation
              {state.BufferBytes >= state.BufferLimit * 0.9 && (
                <span role="alert" className="text-danger">
                  {' '}
                  · Disk buffer near capacity
                </span>
              )}
            </div>
          )}
          {running && state.VectorRunning && !state.BufferLimit && (
            <div>
              Memory buffer · {state.QueueLimit} events. Restarting can lose
              pending events.
            </div>
          )}
        </div>
      )}
      {running && state && !state.Agent && !state.Managed && (
        <div className="space-y-1">
          <strong>
            {state.PendingStop
              ? 'Pending stop. Previous rules may still export logs.'
              : state.SyncState && state.SyncState !== 'Synced'
                ? state.SyncState
                : state.VectorRunning
                  ? 'Vector running'
                  : 'Vector unavailable'}{' '}
            · {state.Readers} active reader{state.Readers === 1 ? '' : 's'}
          </strong>
          <div>
            {state.Live.Rows} rows sent to Vector · {state.Live.Filtered ?? 0}{' '}
            filtered · {state.Live.Dropped} skipped · {state.Live.Bytes} bytes
          </div>
          {state.Live.Problem && <div role="alert">{state.Live.Problem}</div>}
          {state.Live.LastPath && (
            <code className="break-all">{state.Live.LastPath}</code>
          )}
        </div>
      )}
      {((!managed && !state?.Agent && !state?.Managed) ||
        (sharedHost && !s3)) && (
        <details>
          <summary className="cursor-pointer underline">
            Export now · retained Docker logs
          </summary>
          <p className="mt-3 text-sm">
            Local time, up to 24 hours and 64 MiB. Leave the end time empty to
            export through now. Docker may have rotated older logs.
          </p>
          {sharedHost && !!state?.ReviewFrom && !!state.ReviewUntil && (
            <p>
              <button
                className="btn btn-default btn-sm"
                type="button"
                onClick={() => {
                  if (state.ReviewFrom && state.ReviewUntil) {
                    setFrom(localTime(0, state.ReviewFrom * 1000));
                    setUntil(localTime(0, state.ReviewUntil * 1000));
                  }
                }}
              >
                Use migration time range
              </button>{' '}
              Compare the separate export with continuous files. The time ranges
              overlap.
            </p>
          )}
          <div className="flex flex-wrap items-end gap-3">
            <label>
              Container
              <select
                className="form-control"
                value={activeReplica}
                onChange={(e) => setReplica(e.target.value)}
              >
                {replicas.map((c) => (
                  <option key={c.ID} value={c.ID}>
                    {c.Name}
                  </option>
                ))}
              </select>
            </label>
            <label>
              From
              <input
                type="datetime-local"
                step="1"
                className="form-control"
                value={from}
                onChange={(e) => setFrom(e.target.value)}
              />
            </label>
            <label>
              Until
              <input
                type="datetime-local"
                step="1"
                className="form-control"
                value={until}
                onChange={(e) => setUntil(e.target.value)}
              />
            </label>
            {isJson && (
              <label>
                <input
                  type="checkbox"
                  checked={array}
                  onChange={(e) => setArray(e.target.checked)}
                />{' '}
                JSON array
              </label>
            )}
            {delimited && (
              <label>
                <input
                  type="checkbox"
                  checked={header}
                  onChange={(e) => setHeader(e.target.checked)}
                />{' '}
                Include header
              </label>
            )}
            <button
              type="button"
              className="btn btn-primary"
              disabled={invalid || dirty || busy || !activeReplica || !ready}
              onClick={() => job.mutate()}
            >
              Export now
            </button>
          </div>
          {!replicas.length && (
            <p>
              No matching container. Check service overrides or reload after
              redeploy.
            </p>
          )}
          {invalid && (
            <p role="alert">Choose a valid time range within 24 hours.</p>
          )}
          {job.isError && <p role="alert">{(job.error as Error).message}</p>}
        </details>
      )}
      {state?.Job.ID && (
        <div aria-live="polite" className="text-sm">
          <strong>Last export · {state.Job.State}</strong> · {state.Job.Rows}{' '}
          rows · {state.Job.Filtered ?? 0} filtered · {state.Job.Dropped}{' '}
          skipped · {state.Job.Bytes} bytes
          {state.Job.Problem && <div role="alert">{state.Job.Problem}</div>}
          {state.Job.LastPath && (
            <div>
              <code className="break-all">{state.Job.LastPath}</code>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
