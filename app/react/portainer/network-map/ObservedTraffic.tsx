import { Activity, ChevronDown, LocateFixed } from 'lucide-react';
import { useEffect, useState } from 'react';

import { formatMetric } from '@/react/docker/components/ResourceUsage/MiniMetric';

import type { Host } from './graph';
import type { Observed, ObservedRoute } from './observed';
import {
  flowRate,
  hasSample,
  matchedRoutes,
  matchesObservation,
} from './observedProjection';
import { ruleName, Traffic } from './trafficProjection';
import styles from './ObservedTraffic.module.css';

type Report = { host: Host; traffic?: Traffic; observed?: Observed };
type Props = {
  reports: Report[];
  onSelect: (hostId: number, routeId: string) => void;
};
const pageSize = 5;

export function ObservedTraffic({ reports, onSelect }: Props) {
  if (!reports.length) return null;
  return (
    <section className={styles.board} aria-label="Observed traffic">
      <div className={styles.source}>
        <Activity size={15} />
        <strong>HAProxy access logs</strong>
        <span>
          Completed HTTP requests and TCP sessions in retained gateway logs.
          Upstream delivery is unverified.
        </span>
      </div>
      {reports.map((report) => (
        <Gateway key={report.host.Id} report={report} onSelect={onSelect} />
      ))}
    </section>
  );
}

function unavailable({ host, traffic, observed }: Report) {
  if (observed?.Status === 'not_installed' || traffic?.Installed === false)
    return 'No managed HAProxy gateway';
  if (!traffic) return 'Applied routes unavailable';
  if (!traffic.Routes.length) return 'No active routes';
  if (!observed || observed.Status === 'unavailable')
    return 'Access logs unavailable';
  if (observed.Status === 'not_synced')
    return 'Gateway out of sync. Verify the applied revision in Traffic.';
  if (!matchesObservation(host.Id, traffic, observed))
    return 'Gateway or revision changed. Refresh the map.';
  if (observed.Status === 'disabled')
    return 'Access logging is off. Enable it on a route in Traffic.';
  if (!hasSample(observed)) return 'No usable sample. Refresh to retry.';
  return '';
}

function Timestamp({ seconds }: { seconds: number }) {
  const date = new Date(seconds * 1000);
  if (!Number.isFinite(date.getTime())) return <>—</>;
  return (
    <time dateTime={date.toISOString()} title={date.toLocaleString()}>
      {date.toLocaleTimeString()}
    </time>
  );
}

function Freshness({ at }: { at: number }) {
  const [now, setNow] = useState(Date.now);
  // Update the local age only. Fetching follows the map's refresh controls.
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 30000);
    return () => clearInterval(timer);
  }, []);
  const minutes = Math.floor((now / 1000 - at) / 60);
  if (minutes < 1) return null;
  return <span className={styles.age}>{minutes}m ago</span>;
}

function Gateway({
  report,
  onSelect,
}: {
  report: Report;
  onSelect: Props['onSelect'];
}) {
  const [limit, setLimit] = useState(pageSize);
  const { host, traffic, observed } = report;
  const title = `${host.Name} #${host.Id}`;
  const message = unavailable(report);
  if (!observed || !traffic || message)
    return (
      <div className={styles.unavailable}>
        <strong>{title}</strong> {message}
      </div>
    );

  const samples = matchedRoutes(traffic, observed);
  const rows = traffic.Routes.map((rule) => ({
    rule,
    sample: samples.get(rule.ID),
  })).sort((a, b) => (b.sample?.Count ?? 0) - (a.sample?.Count ?? 0));
  const logged = rows.filter(({ sample }) => sample?.Enabled);
  const max = Math.max(1, ...logged.map(({ sample }) => sample?.Count ?? 0));
  const elapsed = observed.SampledAt - observed.From;
  const partial =
    observed.Status === 'partial' || observed.Truncated || observed.Skipped > 0;
  return (
    <details open className={styles.gateway}>
      <summary>
        <ChevronDown size={15} />
        <strong>{title}</strong>
        <span>Revision {observed.Revision}</span>
        <span className={styles.coverage}>
          Logging enabled · {logged.length}/{rows.length}
        </span>
        {partial && (
          <span className={styles.warning}>
            Partial{observed.Truncated && ' · truncated'}
            {observed.Skipped > 0 && ` · ${observed.Skipped} skipped`} · Rates
            hidden
          </span>
        )}
        <span className={styles.range}>
          <Timestamp seconds={observed.From} /> –{' '}
          <Timestamp seconds={observed.SampledAt} />
          {' · '}
          {elapsed === observed.Window
            ? `${elapsed}s`
            : `${elapsed}s of ${observed.Window}s`}
        </span>
        <Freshness at={observed.SampledAt} />
      </summary>
      <div className={styles.scroll}>
        <table aria-label={`Observed routes on ${title}`}>
          <thead>
            <tr>
              {[
                'Route',
                'Volume',
                'Rate',
                '2xx',
                '3xx',
                '4xx',
                '5xx',
                'P95 duration',
                'Bytes',
                'Last seen',
              ].map((h) => (
                <th scope="col" key={h}>
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.slice(0, limit).map(({ rule, sample }) => (
              <tr key={rule.ID}>
                <th scope="row">
                  <button
                    type="button"
                    className={styles.route}
                    aria-label={`Show ${ruleName(rule)} on map`}
                    onClick={() => onSelect(host.Id, rule.ID)}
                  >
                    <LocateFixed size={14} />
                    {ruleName(rule)}
                  </button>
                </th>
                <Counters sample={sample} observed={observed} max={max} />
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {rows.length > pageSize && (
        <button
          type="button"
          className={styles.more}
          onClick={() =>
            setLimit(limit < rows.length ? limit + pageSize : pageSize)
          }
        >
          {limit < rows.length
            ? `Show more routes (${rows.length - limit} remaining)`
            : 'Show top 5 routes'}
        </button>
      )}
    </details>
  );
}

function Counters({
  sample,
  observed,
  max,
}: {
  sample?: ObservedRoute;
  observed: Observed;
  max: number;
}) {
  if (!sample)
    return (
      <td colSpan={9} className={styles.empty}>
        No matching sample
      </td>
    );
  if (!sample.Enabled)
    return (
      <td colSpan={9} className={styles.empty}>
        Logging off
      </td>
    );
  if (!sample.Count)
    return (
      <td colSpan={9} className={styles.empty}>
        No matching entries in the available logs
      </td>
    );
  const rate = flowRate(sample.Count, observed);
  return (
    <>
      <td>
        <div className={styles.volume}>
          <span className={styles.bar} aria-hidden>
            <i style={{ width: `${(100 * sample.Count) / max}%` }} />
          </span>
          <strong>{sample.Count.toLocaleString()}</strong>{' '}
          {sample.TCP ? 'sessions' : 'requests'}
        </div>
        {sample.CanaryCount > 0 && <small>{sample.CanaryCount} canary</small>}
      </td>
      <td>
        {rate === '—' ? rate : `${rate} ${sample.TCP ? 'sessions' : 'req'}/s`}
      </td>
      {sample.TCP ? (
        <td colSpan={4} className={styles.tcp}>
          TCP · no HTTP status
        </td>
      ) : (
        <>
          <td>{sample.Http2xx}</td>
          <td>{sample.Http3xx}</td>
          <td className={sample.Http4xx ? styles.warning : undefined}>
            {sample.Http4xx}
          </td>
          <td className={sample.Http5xx ? styles.error : undefined}>
            {sample.Http5xx}
          </td>
        </>
      )}
      <td>
        {sample.DurationCount > 0 ? (
          <>
            {sample.P95Ms} ms
            {sample.DurationCount < sample.Count && (
              <small>{sample.DurationCount} timed</small>
            )}
          </>
        ) : (
          '—'
        )}
      </td>
      <td>{formatMetric(sample.Bytes, 'bytes')}</td>
      <td>{sample.LastSeen ? <Timestamp seconds={sample.LastSeen} /> : '—'}</td>
    </>
  );
}
