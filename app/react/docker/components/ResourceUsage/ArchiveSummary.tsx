import { useState } from 'react';

import { useMetrics } from './useMetrics';
import { formatMetric } from './MiniMetric';
import styles from './Monitoring.module.css';

interface Collector {
  ContainerID?: string;
  SyncState?: string;
  LocalLimit?: number;
  Storage?: { HostWorker?: boolean };
  DailyWorkers?: Record<
    string,
    { Service: string; Settings: { Pattern: string } }
  >;
}
interface Daily {
  State: string;
  Report?: {
    At: string;
    Results: { Date: string; Status: string; Problem: string }[];
  };
}
interface Delivery {
  Worker?: { LimitBytes: number; RemainingBytes: number };
}

// Fetch details only for a selected worker. A delivery probe can start a
// short-lived helper, so leave it explicitly opt-in.
export function ArchiveSummary({
  id,
  interval,
}: {
  id: number;
  interval: number;
}) {
  const [selected, choose] = useState('');
  const [probe, setProbe] = useState(false);
  const status = useMetrics<Collector>(
    id,
    true,
    interval,
    undefined,
    undefined,
    `/stacks/log-mappings/collector?environmentId=${id}`
  );
  const collector = status.isError ? undefined : status.data;
  const workers = collector?.DailyWorkers || {};
  const worker = workers[selected];
  const daily = useMetrics<Daily>(
    id,
    !!worker,
    interval,
    undefined,
    undefined,
    `/stacks/log-mappings/daily?environmentId=${id}&ruleId=${encodeURIComponent(selected)}`
  );
  const hasQuota = !!collector?.Storage?.HostWorker;
  const delivery = useMetrics<Delivery>(
    id,
    probe && hasQuota,
    interval ? Math.max(interval, 60000) : 0,
    undefined,
    undefined,
    `/stacks/log-mappings/collector/delivery?environmentId=${id}&containerId=${collector?.ContainerID}`
  );
  const quota = delivery.isError ? undefined : delivery.data?.Worker;
  if (!collector?.ContainerID) return null;
  return (
    <section className={styles.panel}>
      <h4>Managed Vector</h4>
      <div className={styles.tools}>
        <span>Configuration · {collector.SyncState || 'Unknown'}</span>
        <span>Daily schedules · {Object.keys(workers).length}</span>
        {!!collector.LocalLimit && (
          <span>
            Archive limit · {formatMetric(collector.LocalLimit, 'bytes')}
          </span>
        )}
        {hasQuota && (
          <button
            className="btn btn-default"
            type="button"
            onClick={() => setProbe(!probe)}
          >
            {probe ? 'Hide archive quota' : 'Check archive quota'}
          </button>
        )}
      </div>
      {probe && hasQuota && (
        <p>
          {quota
            ? `${formatMetric(quota.RemainingBytes, 'bytes')} free of ${formatMetric(quota.LimitBytes, 'bytes')}`
            : delivery.isFetching
              ? 'Collecting…'
              : 'Quota unavailable'}
        </p>
      )}
      {Object.keys(workers).length > 0 && (
        <div className="mt-3">
          <label>
            Daily file status
            <select
              className="form-control"
              value={worker ? selected : ''}
              onChange={(e) => choose(e.target.value)}
            >
              <option value="">Choose a schedule</option>
              {Object.entries(workers).map(([key, item]) => (
                <option key={key} value={key}>
                  {item.Service} · {item.Settings.Pattern} · {key.slice(0, 8)}
                </option>
              ))}
            </select>
          </label>
        </div>
      )}
      {worker &&
        (daily.isError ? (
          <p>Status unavailable</p>
        ) : (
          <div>
            <strong>{daily.data?.State || 'Collecting…'}</strong>
            {daily.data?.Report && (
              <>
                <span>
                  {' '}
                  · {new Date(daily.data.Report.At).toLocaleString()}
                </span>
                {daily.data.Report.Results.map((row) => (
                  <div key={row.Date}>
                    {row.Date} · {row.Status} {row.Problem}
                  </div>
                ))}
              </>
            )}
          </div>
        ))}
    </section>
  );
}
