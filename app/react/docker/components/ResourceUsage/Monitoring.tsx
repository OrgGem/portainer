import { useEffect, useState } from 'react';
import {
  Activity,
  ArrowRight,
  HardDrive,
  Cpu,
  MemoryStick,
} from 'lucide-react';

import { useCurrentEnvironment } from '@/react/hooks/useCurrentEnvironment';
import { useCurrentUser } from '@/react/hooks/useUser';
import {
  Environment,
  EnvironmentStatus,
} from '@/react/portainer/environments/types';
import { useGroups } from '@/react/portainer/environments/environment-groups/queries';
import { supportsNetworkMap } from '@/react/portainer/network-map/supportsNetworkMap';

import { PageHeader } from '@@/PageHeader';
import { Link } from '@@/Link';

import { ResourcePolicy } from './ResourcePolicy/ResourcePolicy';
import { useResourcePolicy } from './ResourcePolicy/useResourcePolicy';
import { ArchiveSummary } from './ArchiveSummary';
import { formatMetric } from './MiniMetric';
import { Metric, ResourceUsage } from './types';
import { minimumDelay, useMetrics } from './useMetrics';
import { Batch, Measure, Workload, measures, running, top } from './workloads';
import styles from './Monitoring.module.css';

function percent(m?: Metric) {
  return m && m.used !== null && m.total ? (100 * m.used) / m.total : null;
}

function Meter({ metric }: { metric?: Metric }) {
  const pct = percent(metric);
  return (
    <>
      {pct !== null ? `${pct.toFixed(1)}%` : 'Unavailable'}
      {pct !== null && (
        <div className={styles.track}>
          <span
            className={pct >= 90 ? styles.warning : undefined}
            style={{ width: `${Math.min(100, pct)}%` }}
          />
        </div>
      )}
      {metric?.total != null && (
        <div className={styles.muted}>
          {metric.used !== null &&
            `${formatMetric(metric.used, metric.unit)} / `}
          {formatMetric(metric.total, metric.unit)}
        </div>
      )}
    </>
  );
}
function useClock() {
  const [now, set] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => set(Date.now()), 5000);
    return () => clearInterval(timer);
  }, []);
  return now;
}
function age(now: number, at?: string) {
  if (!at) return 'No sample';
  const seconds = Math.max(0, Math.floor((now - Date.parse(at)) / 1000));
  return seconds < 60 ? `${seconds}s ago` : `${Math.floor(seconds / 60)}m ago`;
}
function status(
  env: Environment,
  data: ResourceUsage | undefined,
  error: unknown,
  now: number,
  interval: number
) {
  if (env.Status !== EnvironmentStatus.Up) return 'Offline';
  if (error)
    return (error as { response?: { status: number } }).response?.status === 403
      ? 'Access denied'
      : 'Unavailable';
  if (!data) return 'Collecting';
  if (now - Date.parse(data.sampledAt) > 2 * (interval || minimumDelay))
    return 'Stale';
  return [data.cpu, data.memory, data.mounts[0]?.data].some(
    (m) => percent(m) === null
  )
    ? 'Partial'
    : 'Online';
}
function Badge({ text }: { text: string }) {
  return (
    <span className={styles.status} data-ok={text === 'Online'}>
      {text}
    </span>
  );
}

function Interval({
  value,
  set,
}: {
  value: number;
  set: (value: number) => void;
}) {
  return (
    <label>
      Refresh
      <select
        className="form-control"
        value={value}
        onChange={(e) => set(Number(e.target.value))}
      >
        {[30, 60, 120, 300, 0].map((n) => (
          <option key={n} value={n * 1000}>
            {n ? `${n}s` : 'Off'}
          </option>
        ))}
      </select>
    </label>
  );
}
function DetailLink({
  env,
  children,
}: {
  env: Environment;
  children: React.ReactNode;
}) {
  if (env.Status !== EnvironmentStatus.Up) return <>{children}</>;
  return (
    <Link
      to="docker.monitoring"
      params={{ endpointId: env.Id }}
      data-cy={`monitor-${env.Id}`}
    >
      {children}
    </Link>
  );
}

function HostRow({
  env,
  interval,
  now,
}: {
  env: Environment;
  interval: number;
  now: number;
}) {
  const q = useMetrics(env.Id, env.Status === EnvironmentStatus.Up, interval);
  const u =
    q.isError || env.Status !== EnvironmentStatus.Up ? undefined : q.data;
  return (
    <tr>
      <td>
        <DetailLink env={env}>
          <strong>{env.Name}</strong>
        </DetailLink>
        <div className={styles.muted}>
          {env.Type === 2 ? 'Agent' : 'Docker'}
        </div>
      </td>
      <td>
        <Badge text={status(env, u, q.error, now, interval)} />
      </td>
      <td>
        <Meter metric={u?.cpu} />
      </td>
      <td>
        <Meter metric={u?.memory} />
      </td>
      <td title={u?.mounts[0]?.target}>
        <Meter metric={u?.mounts[0]?.data} />
      </td>
      <td>
        {age(now, u?.sampledAt)}
        <div className={styles.muted}>{u?.source}</div>
      </td>
    </tr>
  );
}

export function GlobalMonitoring() {
  const { isPureAdmin } = useCurrentUser();
  const groups = useGroups({ enabled: isPureAdmin });
  const [interval, setIntervalMs] = useState(minimumDelay);
  const [search, setSearch] = useState('');
  const [group, setGroup] = useState('');
  const [state, setState] = useState('');
  const [page, setPage] = useState(0);
  const now = useClock();
  const hosts = useMetrics<Environment[]>(
    0,
    true,
    interval,
    undefined,
    undefined,
    'inventory'
  );
  const list = (hosts.isError ? [] : hosts.data || []).filter(
    supportsNetworkMap
  );
  const filtered = list.filter(
    (env) =>
      env.Name.toLowerCase().includes(search.toLowerCase()) &&
      (!group || String(env.GroupId) === group) &&
      (!state || String(env.Status) === state)
  );
  const start = Math.min(
    page * 10,
    Math.max(0, Math.floor((filtered.length - 1) / 10) * 10)
  );
  const shown = filtered.slice(start, start + 10);
  return (
    <>
      <PageHeader
        title="Global Monitoring"
        breadcrumbs={['Global Monitoring']}
      />
      <div className={styles.page}>
        <section className={styles.panel}>
          <div className={styles.header}>
            <div className={styles.title}>
              <Activity size={18} /> Docker environments
            </div>
            <div className={styles.tools}>
              <Interval value={interval} set={setIntervalMs} />
            </div>
          </div>
          <div className={styles.summary}>
            <span>
              <b>{list.length}</b> Environments
            </span>
            <span>
              <b>
                {list.filter((h) => h.Status === EnvironmentStatus.Up).length}
              </b>{' '}
              Online
            </span>
            <span>
              <b>
                {list.filter((h) => h.Status === EnvironmentStatus.Down).length}
              </b>{' '}
              Offline
            </span>
            <span className={styles.muted}>
              Sampling{' '}
              {shown.filter((h) => h.Status === EnvironmentStatus.Up).length}{' '}
              online hosts on this page
            </span>
          </div>
        </section>
        <section className={styles.panel}>
          <div className={styles.tools}>
            <input
              aria-label="Search environments"
              placeholder="Search environments"
              className="form-control"
              value={search}
              onChange={(e) => {
                setSearch(e.target.value);
                setPage(0);
              }}
            />
            <select
              aria-label="Environment group"
              className="form-control"
              value={group}
              onChange={(e) => {
                setGroup(e.target.value);
                setPage(0);
              }}
            >
              <option value="">All groups</option>
              {Array.from(new Set(list.map((h) => h.GroupId))).map((id) => (
                <option key={id} value={id}>
                  {groups.data?.find((g) => g.Id === id)?.Name || `Group ${id}`}
                </option>
              ))}
            </select>
            <select
              aria-label="Connection status"
              className="form-control"
              value={state}
              onChange={(e) => {
                setState(e.target.value);
                setPage(0);
              }}
            >
              <option value="">All connections</option>
              <option value={EnvironmentStatus.Up}>Online</option>
              <option value={EnvironmentStatus.Down}>Offline</option>
            </select>
          </div>
          <div className={styles.scroll}>
            <table className={styles.table}>
              <thead>
                <tr>
                  {[
                    'Environment',
                    'Status',
                    'CPU',
                    'RAM',
                    'Docker filesystem',
                    'Sample / source',
                  ].map((title) => (
                    <th key={title}>{title}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {shown.map((env) => (
                  <HostRow
                    key={env.Id}
                    env={env}
                    interval={interval}
                    now={now}
                  />
                ))}
              </tbody>
            </table>
          </div>
          {!shown.length && (
            <p>
              {hosts.isError
                ? 'Environments unavailable'
                : hosts.data
                  ? 'No matching Docker environments'
                  : 'Collecting environments…'}
            </p>
          )}
          <div className={styles.header}>
            <small>
              Showing {shown.length ? start + 1 : 0}–{start + shown.length} of{' '}
              {filtered.length}
            </small>
            <div className={styles.tools}>
              <button
                type="button"
                className="btn btn-default"
                disabled={!start}
                onClick={() => setPage(start / 10 - 1)}
              >
                Previous
              </button>
              <button
                type="button"
                className="btn btn-default"
                disabled={start + 10 >= filtered.length}
                onClick={() => setPage(start / 10 + 1)}
              >
                Next
              </button>
            </div>
          </div>
        </section>
      </div>
    </>
  );
}

export function HostHealth({ env }: { env: Environment }) {
  const now = useClock();
  const q = useMetrics(env.Id, env.Status === EnvironmentStatus.Up);
  const u =
    q.isError || env.Status !== EnvironmentStatus.Up ? undefined : q.data;
  return (
    <section className={styles.panel}>
      <div className={styles.header}>
        <div className={styles.tools}>
          <strong>Host health</strong>
          <Badge text={status(env, u, q.error, now, minimumDelay)} />
          <small>{age(now, u?.sampledAt)}</small>
        </div>
        <DetailLink env={env}>
          View monitoring <ArrowRight size={14} />
        </DetailLink>
      </div>
      {u && (
        <div className={styles.grid}>
          {[
            { name: 'CPU', m: u.cpu },
            { name: 'RAM', m: u.memory },
            { name: 'Docker filesystem', m: u.mounts[0]?.data },
          ].map(({ name, m }) => (
            <div key={name} className="mt-3">
              <strong>{name}</strong> <Meter metric={m} />
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

function Trend({
  history,
  interval,
  index,
}: {
  history: ResourceUsage[];
  interval: number;
  index: number;
}) {
  const first = Date.parse(history[0].sampledAt);
  const last = Date.parse(history[history.length - 1].sampledAt);
  const dots = history.map((h) => ({
    time: Date.parse(h.sampledAt),
    pct: percent([h.cpu, h.memory, h.mounts[0]?.data][index]),
  }));
  function x(t: number) {
    return 2 + ((t - first) / Math.max(1, last - first)) * 296;
  }
  function y(pct: number) {
    return 52 - Math.max(0, Math.min(100, pct)) * 0.48;
  }
  return (
    <svg
      className={styles.chart}
      viewBox="0 0 300 56"
      preserveAspectRatio="none"
      aria-label="Usage history in this session"
      role="img"
    >
      {[0, 50, 100].map((n) => (
        <line
          key={n}
          x1="0"
          x2="300"
          y1={y(n)}
          y2={y(n)}
          stroke="currentColor"
          opacity=".18"
        />
      ))}
      {dots.map(({ time, pct }, i) => {
        const prev = dots[i - 1];
        if (pct === null) return null;
        return (
          <g key={time}>
            {prev?.pct != null &&
              time - prev.time <= 2 * (interval || minimumDelay) && (
                <line
                  x1={x(prev.time)}
                  y1={y(prev.pct)}
                  x2={x(time)}
                  y2={y(pct)}
                  stroke="currentColor"
                  strokeWidth="2"
                />
              )}
            <circle cx={x(time)} cy={y(pct)} r={2} fill="currentColor">
              <title>
                {new Date(time).toLocaleTimeString()} · {pct.toFixed(1)}%
              </title>
            </circle>
          </g>
        );
      })}
    </svg>
  );
}

function Overview({
  data,
  history,
  interval,
}: {
  data: ResourceUsage;
  history: ResourceUsage[];
  interval: number;
}) {
  return (
    <>
      <div className={styles.grid}>
        {[
          { label: 'CPU', metric: data.cpu, Icon: Cpu },
          { label: 'Memory', metric: data.memory, Icon: MemoryStick },
          {
            label: 'Docker filesystem',
            metric: data.mounts[0]?.data,
            Icon: HardDrive,
          },
        ].map(({ label, metric, Icon }, index) => {
          const pct = percent(metric);
          return (
            <section key={label} className={styles.panel}>
              <div className={styles.header}>
                <strong>{label}</strong>
                <Icon size={18} />
              </div>
              <div className={styles.value}>
                {pct === null ? 'Unavailable' : `${pct.toFixed(1)}%`}
              </div>
              <div className={styles.muted}>
                {metric && metric.total != null
                  ? `${formatMetric(metric.used, metric.unit)} / ${formatMetric(metric.total, metric.unit)}`
                  : 'No capacity reported'}
              </div>
              {history.length > 0 && (
                <Trend index={index} history={history} interval={interval} />
              )}
              <small>
                {index === 2 ? data.mounts[0]?.target : metric?.basis}
              </small>
            </section>
          );
        })}
      </div>
      <div className={styles.muted}>
        Session history · {history.length} of 60 samples · {data.source} ·{' '}
        {new Date(data.sampledAt).toLocaleString()}
      </div>
      {data.notes.map((note) => (
        <div key={note}>{note}</div>
      ))}
    </>
  );
}

function Replica({ item }: { item: Workload }) {
  return (
    <div className={styles.tools}>
      <Link
        to="docker.containers.container"
        params={{ id: item.id }}
        data-cy={`container-${item.id}`}
      >
        {item.name}
      </Link>
      <small>{item.state}</small>
      <Link
        to="docker.containers.container.logs"
        params={{ id: item.id }}
        data-cy={`logs-${item.id}`}
      >
        Logs
      </Link>
    </div>
  );
}

function Ranking({ batch, services }: { batch: Batch; services: boolean }) {
  const [by, setBy] = useState<Measure>('cpu');
  const [size, setSize] = useState(5);
  const rows = top(batch.containers, by, services).slice(0, size);
  const live = batch.containers.filter(running);
  const count = live.filter((r) => r.usage?.[by] != null).length;
  function format(n: number) {
    return by === 'cpu'
      ? n.toFixed(3)
      : formatMetric(n, 'bytes') + (by === 'memory' ? '' : '/s');
  }
  return (
    <section className={styles.panel}>
      <div className={styles.header}>
        <div>
          <strong>{services ? 'Top services' : 'Top containers'}</strong>
          <div className={styles.muted}>
            Measured {count} of {live.length} running containers ·{' '}
            {new Date(batch.sampledAt).toLocaleTimeString()}
          </div>
        </div>
        <div className={styles.tools}>
          <select
            aria-label="Rank by"
            className="form-control"
            value={by}
            onChange={(e) => setBy(e.target.value as Measure)}
          >
            {Object.entries(measures).map(([key, name]) => (
              <option key={key} value={key}>
                {name}
              </option>
            ))}
          </select>
          <select
            aria-label="Ranking size"
            className="form-control"
            value={size}
            onChange={(e) => setSize(Number(e.target.value))}
          >
            <option value={5}>Top 5</option>
            <option value={10}>Top 10</option>
          </select>
        </div>
      </div>
      {batch.accounting === false && (by === 'cpu' || by === 'memory') && (
        <p role="status">
          Docker cgroup accounting is disabled. Per-container CPU and memory are
          unavailable.
        </p>
      )}
      {count !== live.length && (
        <p className="mt-3">
          Partial coverage. Only fully measured groups are ranked. Rates require
          two samples since startup.
        </p>
      )}
      {!rows.length ? (
        <p className="mt-4">No complete samples for this metric.</p>
      ) : (
        <div className={styles.scroll}>
          <table className={styles.table}>
            <thead>
              <tr>
                <th>{services ? 'Project / service' : 'Container'}</th>
                {services && <th>Replicas</th>}
                <th>{measures[by]}</th>
                <th>Relative load</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={row.key}>
                  <td>
                    {services ? (
                      <details>
                        <summary>{row.name}</summary>
                        {row.members.map((m) => (
                          <Replica key={m.id} item={m} />
                        ))}
                      </details>
                    ) : (
                      <Replica item={row.members[0]} />
                    )}
                  </td>
                  {services && <td>{row.members.length}</td>}
                  <td>{format(row.value)}</td>
                  <td>
                    <div className={styles.track}>
                      <span
                        style={{
                          width: `${(100 * row.value) / (rows[0].value || 1)}%`,
                        }}
                      />
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function Storage({
  data,
  id,
  admin,
}: {
  data: ResourceUsage;
  id: number;
  admin: boolean;
}) {
  return (
    <section className={styles.panel}>
      <div className={styles.header}>
        <strong>Host filesystems</strong>
        {admin && (
          <Link
            to="portainer.logMappings"
            params={{ environmentId: id }}
            data-cy="monitor-collectors"
          >
            Log mappings &amp; collectors
          </Link>
        )}
      </div>
      <p className={styles.muted}>
        {data.storageSampledAt &&
          new Date(data.storageSampledAt).toLocaleString()}{' '}
        · Shared mounts can report the same capacity. Sizes are not summed.
      </p>
      {!data.mounts.length ? (
        <p>Storage unavailable</p>
      ) : (
        <div className={styles.scroll}>
          <table className={styles.table}>
            <thead>
              <tr>
                <th>Mount point</th>
                <th>Type</th>
                <th>Usage</th>
                <th>Free</th>
              </tr>
            </thead>
            <tbody>
              {data.mounts.map((m) => (
                <tr key={m.target}>
                  <td>
                    {m.target}
                    {m.readOnly ? ' · Read only' : ''}
                  </td>
                  <td>{m.type}</td>
                  <td>
                    <Meter metric={m.data} />
                  </td>
                  <td>
                    {m.data.total != null && m.data.used != null
                      ? formatMetric(m.data.total - m.data.used, 'bytes')
                      : 'Unavailable'}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function workloadErrorMessage(error: unknown) {
  const res = (
    error as { response?: { status?: number; data?: { message?: string } } }
  )?.response;
  if (res?.status === 400 && res.data?.message) return res.data.message;
  if (res?.status === 403)
    return 'Workload metrics unavailable. Check container permissions.';
  return 'Workload metrics unavailable.';
}

export function EnvironmentMonitoring() {
  const { user, isPureAdmin } = useCurrentUser();
  const { data: env } = useCurrentEnvironment();
  if (!env) return <p>Loading environment…</p>;
  if (!supportsNetworkMap(env))
    return <p>Monitoring requires a Docker environment.</p>;
  if (env.Snapshots?.[0]?.Swarm)
    return <p>Monitoring requires a Docker Standalone environment.</p>;
  return <Monitor key={`${env.Id}:${user.Id}`} env={env} admin={isPureAdmin} />;
}

function Monitor({ env, admin }: { env: Environment; admin: boolean }) {
  const [tab, setTab] = useState('Overview');
  const [interval, setIntervalMs] = useState(minimumDelay);
  const online = env.Status === EnvironmentStatus.Up;
  const host = useMetrics(env.Id, online, interval);
  const policy = useResourcePolicy(env.Id, online && admin, interval);
  const loads = useMetrics<Batch>(
    env.Id,
    online && tab !== 'Storage',
    interval,
    undefined,
    undefined,
    'workloads'
  );
  const data = online && !host.isError ? host.data : undefined;
  const batch = online && !loads.isError ? loads.data : undefined;
  const [history, setHistory] = useState<ResourceUsage[]>([]);
  const now = useClock();
  if (!data && history.length) setHistory([]);
  if (data && history[history.length - 1]?.sampledAt !== data.sampledAt)
    setHistory([...history.slice(-59), data]);
  const problems =
    batch?.containers.filter((c) =>
      ['unhealthy', 'restarting'].includes(c.state)
    ) || [];
  const disk = data?.mounts.find(
    (m) =>
      (percent(m.data) ?? 0) >= 90 &&
      (percent(
        history[history.length - 2]?.mounts.find((p) => p.target === m.target)
          ?.data
      ) ?? 0) >= 90
  );
  const state = status(env, data, host.error, now, interval);
  const ready =
    now -
      Math.max(
        host.dataUpdatedAt,
        host.errorUpdatedAt,
        loads.dataUpdatedAt,
        loads.errorUpdatedAt,
        policy.query.dataUpdatedAt,
        policy.query.errorUpdatedAt
      ) >=
    minimumDelay;
  return (
    <>
      <PageHeader title="Monitoring" breadcrumbs={['Monitoring']} />
      <div className={styles.page}>
        <section className={styles.panel}>
          <div className={styles.header}>
            <div className={styles.tools}>
              <strong className={styles.title}>{env.Name}</strong>
              <Badge text={state} />
              <small>{age(now, data?.sampledAt)}</small>
            </div>
            <div className={styles.tools}>
              {admin && (
                <Link
                  to="portainer.networkMap"
                  params={{ environmentId: env.Id }}
                  data-cy="monitor-map"
                >
                  Network map
                </Link>
              )}
              <Interval value={interval} set={setIntervalMs} />
              <button
                type="button"
                className="btn btn-default"
                disabled={
                  !online ||
                  !ready ||
                  host.isFetching ||
                  loads.isFetching ||
                  policy.query.isFetching ||
                  policy.mutation.isLoading
                }
                onClick={() => {
                  host.refresh();
                  if (admin) policy.query.refresh();
                  if (tab !== 'Storage') loads.refresh();
                }}
              >
                Refresh now
              </button>
            </div>
          </div>
          {tab !== 'Storage' && batch && (
            <div className={styles.summary}>
              <span>
                <b>{batch.containers.filter(running).length}</b> Running
              </span>
              <span>
                <b>
                  {
                    batch.containers.filter((c) => c.state === 'unhealthy')
                      .length
                  }
                </b>{' '}
                Unhealthy
              </span>
              <span>
                <b>
                  {
                    batch.containers.filter((c) => c.state === 'restarting')
                      .length
                  }
                </b>{' '}
                Restarting
              </span>
              <span className={styles.muted}>
                Workloads · {age(now, batch.sampledAt)}
              </span>
            </div>
          )}
          {disk && (
            <p role="alert">
              Low disk space on {disk.target} · 90% or more used for two samples
            </p>
          )}
        </section>
        {admin && online && (
          <ResourcePolicy
            id={env.Id}
            host={data}
            workloads={batch?.containers || []}
            source={policy}
          />
        )}
        <div className={styles.tabs}>
          {['Overview', 'Top services', 'Containers', 'Storage'].map((name) => (
            <button
              type="button"
              key={name}
              aria-pressed={tab === name}
              onClick={() => setTab(name)}
            >
              {name}
            </button>
          ))}
        </div>
        {tab === 'Overview' && data && (
          <Overview data={data} history={history} interval={interval} />
        )}
        {tab === 'Overview' && problems.length > 0 && (
          <section className={styles.panel}>
            <h4>Needs attention</h4>
            {problems.map((c) => (
              <Replica item={c} key={c.id} />
            ))}
          </section>
        )}
        {tab === 'Storage' && data && (
          <Storage data={data} id={env.Id} admin={admin} />
        )}
        {tab === 'Storage' && online && admin && (
          <ArchiveSummary id={env.Id} interval={interval} />
        )}
        {tab !== 'Storage' &&
          online &&
          (batch ? (
            <Ranking batch={batch} services={tab !== 'Containers'} />
          ) : (
            <p>
              {loads.isError
                ? workloadErrorMessage(loads.error)
                : 'Collecting workload metrics…'}
            </p>
          ))}
      </div>
    </>
  );
}
