import { Activity, ChevronDown, ChevronUp, ExternalLink } from 'lucide-react';
import { useEffect, useState } from 'react';

import { formatMetric } from '@/react/docker/components/ResourceUsage/MiniMetric';
import type { Metric } from '@/react/docker/components/ResourceUsage/types';
import {
  minimumDelay,
  useMetrics,
} from '@/react/docker/components/ResourceUsage/useMetrics';
import {
  Batch,
  running,
} from '@/react/docker/components/ResourceUsage/workloads';

import { Link } from '@@/Link';

import type { TopologyNode } from './topology';

export function TopologyMonitoring({ node }: { node: TopologyNode }) {
  const [open, setOpen] = useState(false);
  const Chevron = open ? ChevronUp : ChevronDown;
  return (
    <section className="mt-3" aria-label="Resource monitoring">
      <button
        type="button"
        aria-expanded={open}
        className="w-full"
        onClick={() => setOpen(!open)}
      >
        <Activity size={15} /> Monitoring <Chevron size={14} />
      </button>
      {open && <Readings node={node} />}
    </section>
  );
}

function Readings({ node }: { node: TopologyNode }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 5000);
    return () => clearInterval(timer);
  }, []);
  const containers =
    node.kind === 'container'
      ? (node.members || [node]).filter((m) => m.running)
      : [];
  const target = node.nodeName || containers[0]?.nodeName;
  const id = node.host.Id;
  const host = useMetrics(id, true, minimumDelay, undefined, target);
  const workloads = useMetrics<Batch>(
    id,
    !!containers.length,
    minimumDelay,
    undefined,
    target,
    'workloads'
  );
  const sample = host.isError ? undefined : host.data;
  const batch = workloads.isError ? undefined : workloads.data;

  return (
    <div className="mt-2 space-y-2 text-xs">
      <div>
        <strong>Host · {node.host.Name}</strong>
        {sample ? (
          <>
            <SampleTime now={now} at={sample.sampledAt} />
            <HostRow label="CPU" metric={sample.cpu} />
            <HostRow label="RAM" metric={sample.memory} />
            <HostRow label="Docker disk" metric={sample.mounts?.[0]?.data} />
            {sample.storageSampledAt &&
              sample.storageSampledAt !== sample.sampledAt && (
                <SampleTime
                  now={now}
                  at={sample.storageSampledAt}
                  label="Disk"
                />
              )}
            <div className="text-muted">{sample.source}</div>
            {sample.notes?.map((note) => (
              <div key={note}>{note}</div>
            ))}
          </>
        ) : (
          <Pending error={host.error} />
        )}
      </div>
      {node.kind === 'container' && (
        <div>
          <strong>{node.members ? 'Running replicas' : 'Container'}</strong>
          {!containers.length ? (
            <div>No running containers.</div>
          ) : batch ? (
            <WorkloadRows
              ids={containers.map((c) => c.id)}
              batch={batch}
              now={now}
            />
          ) : (
            <Pending error={workloads.error} />
          )}
        </div>
      )}
      <div className="text-muted">Refreshes every 30s while open.</div>
      <Link
        to="docker.monitoring"
        params={{ endpointId: id }}
        data-cy="map-monitoring"
      >
        Open monitoring <ExternalLink size={12} />
      </Link>
    </div>
  );
}

function Pending({ error }: { error: unknown }) {
  const status = (error as { response?: { status?: number } } | null)?.response
    ?.status;
  if (status === 401 || status === 403) return <div>Access denied</div>;
  return <div>{error ? 'Metrics unavailable' : 'Collecting…'}</div>;
}

function SampleTime({
  now,
  at,
  label = 'Sample',
}: {
  now: number;
  at: string;
  label?: string;
}) {
  const elapsed = now - Date.parse(at);
  if (!Number.isFinite(elapsed)) return <div>Sample time unavailable</div>;
  const seconds = Math.max(0, Math.floor(elapsed / 1000));
  return (
    <div className="text-muted">
      {label} ·{' '}
      <time dateTime={at} title={new Date(at).toLocaleString()}>
        {seconds}s ago
      </time>
      {elapsed > 2 * minimumDelay && ' · Stale'}
    </div>
  );
}

function Row({ label, value }: { label: string; value: string }) {
  return (
    <div className="my-1 flex justify-between gap-2">
      <span>{label}</span>
      <span className="text-right tabular-nums">{value}</span>
    </div>
  );
}

function HostRow({ label, metric }: { label: string; metric?: Metric }) {
  if (metric?.used == null) return <Row label={label} value="Unavailable" />;
  const used = formatMetric(metric.used, metric.unit);
  const usage = metric.total
    ? `${used} · ${((100 * metric.used) / metric.total).toFixed(1)}%`
    : used;
  return <Row label={label} value={usage} />;
}

function WorkloadRows({
  ids,
  batch,
  now,
}: {
  ids: string[];
  batch: Batch;
  now: number;
}) {
  // Use exact Docker IDs, including after a redeploy. Never substitute a
  // same-named workload or add a partial subset of a service's replicas.
  const pending = new Set(ids);
  const samples = batch.containers.flatMap((row) =>
    running(row) && row.usage && pending.delete(row.id) ? [row.usage] : []
  );
  if (samples.length !== ids.length) {
    return (
      <>
        <SampleTime now={now} at={batch.sampledAt} label="Batch" />
        <div>
          Incomplete sample · {samples.length} of {ids.length} measured
        </div>
      </>
    );
  }
  const oldest = samples.reduce((a, b) =>
    Date.parse(a.at) <= Date.parse(b.at) ? a : b
  );
  function total(field: 'cpu' | 'memory' | 'rx' | 'tx') {
    if (batch.accounting === false && (field === 'cpu' || field === 'memory'))
      return 'Unavailable';
    let sum = 0;
    for (const sample of samples) {
      const value = sample[field];
      if (value == null || !Number.isFinite(value)) return 'Unavailable';
      sum += value;
    }
    if (field === 'cpu') return `${sum.toFixed(3)} cores`;
    return formatMetric(sum, 'bytes') + (field === 'memory' ? '' : '/s');
  }
  return (
    <>
      <SampleTime
        now={now}
        at={oldest.at}
        label={samples.length > 1 ? 'Oldest sample' : 'Sample'}
      />
      <Row label="CPU" value={total('cpu')} />
      <Row label="RAM" value={total('memory')} />
      <Row label="Network RX" value={total('rx')} />
      <Row label="Network TX" value={total('tx')} />
      {batch.accounting === false && (
        <div>Docker cgroup accounting is disabled.</div>
      )}
      <div className="text-muted">
        Rates need two samples and include all peers.
      </div>
    </>
  );
}
