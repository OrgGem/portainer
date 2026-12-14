import { useRef, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';

import { logCollectorDelivery, logCollectorRetention } from '@api/sdk.gen';
import type {
  LogexportDelivery,
  LogexportDeliveryRow,
  LogexportWorkerResult,
  LogexportWorkerStatus,
} from '@api/types.gen';

import { bytes } from './bytes';
import styles from './Logs.module.css';

type Target = { environmentId: number; containerId: string };

export function DeliveryPanel({
  hostWorker,
  ...target
}: Target & { hostWorker: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <section aria-label="Log delivery">
      <button
        type="button"
        className="btn btn-default"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {open ? 'Hide delivery and retention' : 'View delivery and retention'}
      </button>
      {open && (
        <LiveDelivery
          key={target.containerId}
          target={target}
          hostWorker={hostWorker}
        />
      )}
    </section>
  );
}

function LiveDelivery({
  target,
  hostWorker,
}: {
  target: Target;
  hostWorker: boolean;
}) {
  const tracked = useRef<Record<string, { sent: number; since: number }>>({});
  const [waiting, setWaiting] = useState<string[]>([]);
  const query = useQuery({
    onSuccess: (next) => {
      const ids: string[] = [];
      const current: Record<string, { sent: number; since: number }> = {};
      if (next?.MetricsAvailable) {
        const checkedAt = next.CheckedAt ?? 0;
        for (const row of next.Rows ?? []) {
          if (row.RuleID && row.Observed && row.Buffered) {
            const prev = tracked.current[row.RuleID];
            const sent = row.Sent ?? 0;
            if (prev && prev.sent === sent) {
              current[row.RuleID] = prev;
              if (checkedAt - prev.since >= 30) {
                ids.push(row.RuleID);
              }
            } else {
              current[row.RuleID] = { sent, since: checkedAt };
            }
          }
        }
      }
      tracked.current = current;
      setWaiting(ids);
    },
    queryKey: ['vector-delivery', target.environmentId, target.containerId],
    queryFn: async () =>
      (await logCollectorDelivery({ query: target, throwOnError: false }))
        .data ?? null,
    refetchInterval: 30000,
    refetchOnWindowFocus: false,
    cacheTime: 0,
    retry: false,
  });
  const { data } = query;
  return (
    <div className={styles.delivery}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong>Delivery by rule</strong>
        <div className="flex items-center gap-3">
          <span className="text-muted text-sm">
            {data?.CheckedAt && !query.isError && (
              <>
                Sampled {new Date(data.CheckedAt * 1000).toLocaleTimeString()} ·
                every 30s
              </>
            )}
          </span>
          <button
            type="button"
            className="btn btn-default btn-sm"
            disabled={query.isFetching}
            onClick={() => query.refetch()}
          >
            Refresh metrics
          </button>
        </div>
      </div>
      {query.isLoading && <p role="status">Reading collector metrics…</p>}
      {(query.isError || data === null) && (
        <p role="alert">
          Live data unavailable. Check the collector and refresh metrics.
        </p>
      )}
      {data && !query.isError && (
        <>
          <Queues sample={data} waiting={waiting} />
          {hostWorker && !data.Worker && (
            <p role="alert">
              Host storage worker unavailable. Check the worker on this Docker
              host.
            </p>
          )}
          {data.Worker && (
            <HostStorage
              target={target}
              worker={data.Worker}
              names={data.Destinations || {}}
              refresh={() => query.refetch()}
            />
          )}
        </>
      )}
    </div>
  );
}

function queueLevel(row: LogexportDeliveryRow) {
  if (row.MaxBytes) return (row.Bytes || 0) / row.MaxBytes;
  if (row.MaxEvents) return (row.Buffered || 0) / row.MaxEvents;
  return undefined;
}

function Queues({
  sample,
  waiting,
}: {
  sample: LogexportDelivery;
  waiting: string[];
}) {
  if (!sample.MetricsAvailable)
    return (
      <p role="alert">
        No current Vector sample. For an older configuration, sync Vector and
        refresh metrics.
      </p>
    );
  if (!sample.Rows?.length)
    return <p>No active export rules on this collector.</p>;
  return (
    <>
      <div className="overflow-x-auto">
        <table
          className={styles.counters}
          aria-label="Vector delivery counters"
        >
          <thead>
            <tr>
              {[
                'Source and destination',
                'Sent',
                'Buffered',
                'Dropped on overflow',
                'Sink discards',
                'Errors',
                'HTTP failures',
              ].map((title) => (
                <th key={title} scope="col">
                  {title}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {sample.Rows.map((row) => {
              const level = queueLevel(row);
              const alert = !!(
                row.Errors ||
                row.HTTPFailures ||
                row.Overflow ||
                row.Discarded
              );
              return (
                <tr key={row.RuleID}>
                  <th scope="row">
                    {row.Source} {row.Service}
                    <div>
                      {row.Kind} · {row.Destination}
                    </div>
                    <small className="text-muted">
                      Rule {row.RuleID?.slice(0, 8)}
                    </small>
                    {!!row.JSONFileSegmentBytes && (
                      <div className="text-sm">
                        Smallest Docker log segment ·{' '}
                        {bytes(row.JSONFileSegmentBytes)}
                        {row.JSONFileSegmentBytes < 1024 * 1024 && (
                          <div role="alert">
                            Rapid rotation can lose logs before Vector reads
                            them. Check Docker max-size and max-file.
                          </div>
                        )}
                      </div>
                    )}
                    {level !== undefined && level >= 0.8 && (
                      <div role="alert">
                        Buffer at {Math.floor(level * 100)}%
                      </div>
                    )}
                    {row.RuleID && waiting.includes(row.RuleID) && (
                      <div role="alert">
                        Events remain buffered with no increase in Sent since
                        the previous sample.{' '}
                        {row.Kind === 'S3' && 'Check the S3 batch interval. '}{' '}
                        Verify delivery before maintenance.
                      </div>
                    )}
                    {alert && <div role="alert">Check delivery history</div>}
                  </th>
                  {row.Observed ? (
                    <>
                      <td>{row.Sent}</td>
                      <td>
                        {row.Buffered} {row.Buffered === 1 ? 'event' : 'events'}
                        {!!row.MaxEvents && <> / {row.MaxEvents}</>}
                        {!!row.MaxBytes && (
                          <div>
                            {bytes(row.Bytes || 0)} / {bytes(row.MaxBytes)}
                          </div>
                        )}
                        {level !== undefined && (
                          <progress
                            aria-label={`Buffer for ${row.Destination}`}
                            max={1}
                            value={level}
                          />
                        )}
                      </td>
                      <td>{row.Overflow}</td>
                      <td>{row.Discarded}</td>
                      <td>{row.Errors}</td>
                      <td>{row.HTTPFailures}</td>
                    </>
                  ) : (
                    <td colSpan={6}>Waiting for metrics</td>
                  )}
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {sample.Rows.some((row) => row.Observed && !!row.Buffered) && (
        <p role="status">
          Delivery is pending. Before image maintenance, stop new input and
          verify that all buffers have drained and the last events arrived.
        </p>
      )}
      <p className="text-muted text-sm">
        Vector reports sent events per activation. Counters can overlap and
        reset on restart. Check the destination to verify receipt.
      </p>
    </>
  );
}

type HostProps = {
  target: Target;
  worker: LogexportWorkerStatus;
  names: Record<string, string>;
  refresh: () => void;
};
function HostStorage({ target, worker, names, refresh }: HostProps) {
  const limit = worker.LimitBytes || 0;
  const free = worker.RemainingBytes || 0;
  return (
    <>
      <div className={styles.usage}>
        <div>
          <strong>Host storage</strong>
          <p>
            {bytes(free)} free of {bytes(limit)}
          </p>
          <progress
            aria-label="Host quota used"
            max={limit}
            value={limit - free}
          />
          {free <= limit * 0.1 && (
            <div role="alert">10% or less of the host quota remains.</div>
          )}
        </div>
        <div>
          Events written<strong>{worker.Written}</strong>
        </div>
        <div>
          Deferred attempts<strong>{worker.Deferred}</strong>
          {!!worker.Deferred && (
            <div role="alert">
              Check quota, disk space and destination approvals.
            </div>
          )}
        </div>
      </div>
      <strong>Host retention</strong>
      <p>
        {worker.DeleteExpired
          ? 'Automatic deletion enabled on the host.'
          : 'Preview only. The host does not delete expired files.'}{' '}
        The worker checks continuous exports at startup and every 15 minutes.
      </p>
      {!worker.ManageRetention && (
        <p>
          Read only. Enable <code>-manage-retention</code> on the worker to edit
          days here.
        </p>
      )}
      {Object.entries(worker.Days || {}).map(([id, days]) => {
        const report = worker.Retention?.[id];
        return (
          <section
            className={styles.estimate}
            key={`${id}-${days}-${worker.DeleteExpired}`}
          >
            <strong>
              {names[id] || id} · {days ? `${days} days` : 'Keep indefinitely'}
            </strong>
            {!!report?.CheckedAt && (
              <p>
                Last scan {new Date(report.CheckedAt * 1000).toLocaleString()} ·{' '}
                {report.Continuous?.Files} expired · {report.Removed?.Files}{' '}
                removed
              </p>
            )}
            {(!!report?.Failed || report?.Problem) && (
              <p role="alert">
                Retention scan incomplete. Check the host volume.
              </p>
            )}
            {worker.ManageRetention && names[id] && (
              <RetentionEditor
                id={id}
                target={target}
                days={days}
                refresh={refresh}
                deleting={!!worker.DeleteExpired}
              />
            )}
          </section>
        );
      })}
    </>
  );
}

function RetentionEditor({
  id,
  target,
  days,
  refresh,
  deleting,
}: {
  id: string;
  target: Target;
  days: number;
  refresh: () => void;
  deleting: boolean;
}) {
  const [input, setInput] = useState(String(days));
  const [preview, setPreview] = useState<LogexportWorkerResult>();
  const [confirmed, setConfirmed] = useState(false);
  const change = useMutation({
    mutationFn: async (apply: boolean) => {
      const { data } = await logCollectorRetention({
        throwOnError: false,
        query: target,
        body: {
          EnvironmentID: target.environmentId,
          DestinationID: id,
          Days: Number(input),
          PreviewID: apply ? preview?.PreviewID : '',
          Confirm: apply,
        },
      });
      if (!data || (apply ? !data.Applied : !data.PreviewID)) return null;
      return data;
    },
    onSuccess: (result) => {
      setConfirmed(false);
      if (!result) setPreview(undefined);
      else if (result.Applied) {
        setPreview(undefined);
        refresh();
      } else setPreview(result);
    },
    onError: () => {
      setPreview(undefined);
      setConfirmed(false);
    },
  });
  const valid = /^\d+$/.test(input) && Number(input) <= 3650;
  return (
    <fieldset disabled={change.isLoading}>
      <div className="flex flex-wrap items-end gap-3">
        <label>
          Retention days (0 keeps all)
          <input
            type="number"
            className="form-control"
            value={input}
            min={0}
            max={3650}
            onChange={(e) => {
              setInput(e.target.value);
              setPreview(undefined);
              setConfirmed(false);
              change.reset();
            }}
          />
        </label>
        <button
          type="button"
          className="btn btn-default"
          disabled={!valid}
          onClick={() => change.mutate(false)}
        >
          Preview retention
        </button>
      </div>
      {preview && (
        <>
          <p role="status">
            {preview.Report?.Continuous?.Files} expired files ·{' '}
            {bytes(preview.Report?.Continuous?.Bytes || 0)}. Preview expires in
            5 minutes.
          </p>
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={confirmed}
              onChange={(e) => setConfirmed(e.target.checked)}
            />
            {Number(input) === 0
              ? 'Keep files indefinitely'
              : deleting
                ? `Allow deletion of files older than ${input} days on the next scan`
                : `Save ${input} days in preview mode`}
          </label>
          <button
            type="button"
            className="btn btn-primary"
            disabled={!confirmed}
            onClick={() => change.mutate(true)}
          >
            Save retention
          </button>
        </>
      )}
      {(change.isError || change.data === null) && (
        <p role="alert">
          Change unconfirmed. Refresh metrics and preview again.
        </p>
      )}
      {change.data?.Applied && (
        <p role="status">Worker confirmed the policy.</p>
      )}
    </fieldset>
  );
}
