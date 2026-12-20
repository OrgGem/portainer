import {
  Activity,
  ArrowDown,
  ArrowUp,
  ExternalLink,
  Layers,
  X,
} from 'lucide-react';
import { useMemo, useState } from 'react';

import { formatMetric } from '@/react/docker/components/ResourceUsage/MiniMetric';

import { Link } from '@@/Link';

import { kinds, linksLabel, Resource } from './graph';
import { TopologyEdge, TopologyNode } from './topology';
import type { RouteActivity } from './observedProjection';
import { TopologyMonitoring } from './TopologyMonitoring';
import { resourceTypes } from './resourceTypes';
import styles from './TopologyDetails.module.css';

interface Selection {
  edges: TopologyEdge[];
  onSelect(node: TopologyNode): void;
}

export function TopologyDetails({
  selected,
  edges,
  onSelect,
  onClose,
  onReplica,
}: Selection & {
  selected: TopologyNode;
  onClose(): void;
  onReplica(node: Resource): void;
}) {
  const { members } = selected;
  const adjacent = edges.filter(
    (e) => e.from.key === selected.key || e.to.key === selected.key
  );
  const Icon = members ? Layers : resourceTypes[selected.kind].Icon;

  return (
    <aside
      className={styles.inspector}
      aria-label="Resource details"
      key={selected.key}
    >
      <div className={styles.heading}>
        <Icon size={17} />
        {members ? 'Compose service' : resourceTypes[selected.kind].label}
        <button type="button" aria-label="Close details" onClick={onClose}>
          <X size={15} />
        </button>
      </div>
      <h4>{selected.name}</h4>
      <div className={styles.muted}>
        {selected.host.Name} #{selected.host.Id}
      </div>
      {selected.activity && <ActivityDetails activity={selected.activity} />}
      <TopologyMonitoring key={selected.key} node={selected} />
      <Properties node={selected} />
      {selected.managedStack && (
        <div className="mb-2">
          <Link
            to="docker.stacks.stack"
            params={{
              endpointId: selected.host.Id,
              name: selected.managedStack.Name,
              id: selected.managedStack.ID,
              type: 2,
              regular: true,
            }}
            data-cy="map-managed-stack"
          >
            Open stack #{selected.managedStack.ID} <ExternalLink size={13} />
          </Link>
        </div>
      )}
      {['listener', 'route', 'external'].includes(selected.kind) && (
        <Link
          to="portainer.traffic"
          params={{ environmentId: selected.host.Id }}
          data-cy="map-traffic"
        >
          Open traffic <ExternalLink size={13} />
        </Link>
      )}
      {['collector', 'destination'].includes(selected.kind) && (
        <Link
          to="portainer.logMappings"
          params={{ environmentId: selected.host.Id, ruleId: selected.ruleId }}
          data-cy="map-logs"
        >
          Open log mappings <ExternalLink size={13} />
        </Link>
      )}
      {!members &&
        ['network', 'container', 'volume'].includes(selected.kind) && (
          <Link
            to={
              selected.kind === 'volume'
                ? 'docker.volumes.volume'
                : selected.kind === 'network'
                  ? 'docker.networks.network'
                  : 'docker.containers.container'
            }
            params={{
              endpointId: selected.host.Id,
              id: selected.id,
              nodeName: selected.nodeName,
            }}
            data-cy="map-resource-details"
          >
            Open {selected.kind} <ExternalLink size={13} />
          </Link>
        )}
      {members && (
        <>
          <h5>Replicas ({members.length})</h5>
          <Batch
            items={members}
            render={(member) => (
              <button
                type="button"
                className={styles.card}
                key={member.key}
                onClick={() => onReplica(member)}
              >
                <strong>{member.name}</strong>
                <span>{member.status || member.state || 'State unknown'}</span>
              </button>
            )}
          />
        </>
      )}
      <h5>Visible links ({adjacent.length})</h5>
      <Batch
        items={adjacent}
        render={(edge) => (
          <Relationship
            edge={edge}
            selected={selected}
            onSelect={onSelect}
            key={JSON.stringify([
              edge.from.key,
              edge.to.key,
              edge.kind,
              edge.detail,
            ])}
          />
        )}
      />
    </aside>
  );
}

function ActivityDetails({ activity }: { activity: RouteActivity }) {
  const { measurement } = activity;
  const row = measurement?.row;
  return (
    <section className={styles.activity} aria-label="Observed route traffic">
      <strong>
        <Activity size={15} /> {activity.caption}
      </strong>
      {measurement && row ? (
        <>
          <div>{measurement.source}</div>
          <div>{measurement.coverage}</div>
          {row.Count > 0 && (
            <>
              <dl className={styles.metrics}>
                {measurement.rate !== '—' && (
                  <div>
                    <dt>{row.TCP ? 'Sessions/s' : 'Requests/s'}</dt>
                    <dd>{measurement.rate}</dd>
                  </div>
                )}
                <div>
                  <dt>Bytes logged</dt>
                  <dd>{formatMetric(row.Bytes, 'bytes')}</dd>
                </div>
                {!!row.DurationCount && (
                  <>
                    <div>
                      <dt>Mean duration</dt>
                      <dd>{Number(row.AverageMs.toFixed(1))} ms</dd>
                    </div>
                    <div>
                      <dt>P95 duration</dt>
                      <dd>{row.P95Ms} ms</dd>
                    </div>
                  </>
                )}
              </dl>
              <div>
                {row.DurationCount} of {row.Count} timed
              </div>
              {!row.TCP && (
                <div>
                  2xx {row.Http2xx} · 3xx {row.Http3xx} · 4xx {row.Http4xx} ·
                  5xx {row.Http5xx}
                </div>
              )}
              {!!row.CanaryCount && <div>{row.CanaryCount} canary entries</div>}
              {!!row.LastSeen && (
                <div>
                  Last seen {new Date(row.LastSeen * 1000).toLocaleTimeString()}
                </div>
              )}
              {measurement.multipleListeners && (
                <p>HTTP and HTTPS share this total.</p>
              )}
              <p>
                HAProxy logged this route. Upstream delivery and replica
                selection are unverified.
              </p>
            </>
          )}
        </>
      ) : (
        <div>{activity.message}</div>
      )}
    </section>
  );
}

// Keep high-replica services and busy networks cheap to inspect.
function Batch<T>({
  items,
  render,
}: {
  items: T[];
  render: (item: T) => React.ReactNode;
}) {
  const [limit, setLimit] = useState(12);
  return (
    <>
      {items.slice(0, limit).map(render)}
      {limit < items.length && (
        <button
          className={styles.more}
          type="button"
          onClick={() => setLimit(limit + 12)}
        >
          Show more ({items.length - limit} remaining)
        </button>
      )}
    </>
  );
}

function Properties({ node }: { node: TopologyNode }) {
  const { members } = node;
  const resources = members || [node];
  const fields: Record<string, string | string[] | undefined> =
    node.kind === 'network'
      ? {
          Driver: node.driver,
          Scope: node.scope,
          Subnets: node.subnets,
          Gateways: node.gateways,
          Internal:
            node.internal == null ? undefined : node.internal ? 'Yes' : 'No',
          Attachable:
            node.attachable == null
              ? undefined
              : node.attachable
                ? 'Yes'
                : 'No',
        }
      : node.kind !== 'container'
        ? {
            Type: node.summary,
            Details: node.details,
          }
        : {
            'Portainer stack': node.managedStack
              ? [
                  `#${node.managedStack.ID} · ${node.managedStack.Name}`,
                  'Matched by Compose project',
                  `Created · ${new Date(node.managedStack.CreationDate * 1000).toLocaleString()}`,
                ]
              : undefined,
            [node.project ? 'Project' : 'Stack']: node.stack,
            Service: members ? undefined : node.serviceName,
            State: members
              ? `${members.filter((m) => m.running).length} of ${members.length} running`
              : node.status || node.state,
            'One-off task': node.oneOff ? 'Yes' : undefined,
            Image: resources.flatMap((m) => m.image || []),
            'Network mode': resources.flatMap((m) => m.networkMode || []),
            Ports: resources.flatMap((m) => m.ports || []),
          };
  fields.Node = resources.flatMap((m) => m.nodeName || []);
  fields['Label target'] = node.service || node.address;

  return (
    <dl className={styles.fields}>
      {Object.entries(fields).map(([label, value]) => {
        if (!value?.length) return null;
        const values = Array.isArray(value)
          ? Array.from(new Set(value))
          : [value];
        return (
          <div key={label}>
            <dt>{label}</dt>
            <dd>
              <Batch items={values} render={(v) => <div key={v}>{v}</div>} />
            </dd>
          </div>
        );
      })}
    </dl>
  );
}

const source = {
  declared: linksLabel,
  dependency: 'com.docker.compose.depends_on',
  overlay: 'Matching Swarm overlay IDs',
  membership: 'Docker network settings',
  manual: 'Manual annotation',
  traffic: 'Last applied HAProxy revision',
  storage: 'Docker container mounts',
  logs: 'Saved log mapping',
};

function Relationship({
  edge,
  selected,
  onSelect,
}: {
  edge: TopologyEdge;
  selected: TopologyNode;
  onSelect: Selection['onSelect'];
}) {
  const { from, to, kind, detail, sharedNamespace, evidence, count } = edge;
  const outgoing = selected.key === from.key;
  const other = outgoing ? to : from;
  const directional =
    kind !== 'overlay' && (kind !== 'membership' || sharedNamespace);
  const direction = directional ? (outgoing ? '→' : '←') : '↔';
  const replicas = from.members;
  const breakdown =
    evidence && (evidence.length > 1 || !!replicas || !!to.members);
  return (
    <div>
      <button
        type="button"
        className={styles.card}
        onClick={() => onSelect(other)}
      >
        <strong>
          {[other.host.Name, other.members && other.project, other.name]
            .filter(Boolean)
            .join(' / ')}
        </strong>
        <span>
          {direction}{' '}
          {sharedNamespace ? 'Shared network namespace' : kinds[kind]}
        </span>
        {replicas && from.service && count != null && (
          <span>
            {count} of {replicas.length} source{' '}
            {replicas.length === 1 ? 'replica' : 'replicas'}
          </span>
        )}
        {to.members && to.service && edge.targetCount != null && (
          <span>
            {edge.targetCount} of {to.members.length} target{' '}
            {to.members.length === 1 ? 'replica' : 'replicas'}
          </span>
        )}
        {(!breakdown ||
          kind === 'traffic' ||
          kind === 'storage' ||
          kind === 'logs') &&
          detail && <span>{detail}</span>}
        <small>{sharedNamespace ? 'Docker network mode' : source[kind]}</small>
      </button>
      {breakdown && (
        <details className={styles.evidence}>
          <summary>Evidence ({evidence.length})</summary>
          <Batch
            items={evidence}
            render={(item) => (
              <div
                key={JSON.stringify([item.from.key, item.to.key, item.detail])}
              >
                <strong>
                  {item.from.name} {directional ? '→' : '↔'} {item.to.name}
                </strong>
                {item.detail && <div>{item.detail}</div>}
              </div>
            )}
          />
        </details>
      )}
    </div>
  );
}

const columns = {
  name: 'Resource',
  host: 'Environment',
  project: 'Stack / project',
  service: 'Service',
  state: 'State / driver',
  image: 'Image',
  networks: 'Network / IP',
  ports: 'Ports',
};
type SortColumn = keyof typeof columns;
const keys = Object.keys(columns) as SortColumn[];
const pageSize = 25;
const comparer = new Intl.Collator(undefined, {
  numeric: true,
  sensitivity: 'base',
});

function inventoryRows(nodes: TopologyNode[], edges: TopologyEdge[]) {
  const ips = new Map<string, string[]>();
  edges.forEach(({ kind, from, to, detail, sharedNamespace }) => {
    if (kind !== 'membership') return;
    const current = ips.get(from.key) || [];
    current.push(
      sharedNamespace
        ? `Shared with ${to.name}`
        : [to.name, detail].filter(Boolean).join(' · ')
    );
    ips.set(from.key, current);
  });
  // Filters such as cross-environment only can leave a service target
  // without separate nodes for its replicas. Keep each real resource once.
  const resources = new Map<string, Resource>();
  nodes.forEach((n) =>
    (n.members || [n]).forEach((member) => resources.set(member.key, member))
  );
  return Array.from(resources.values(), (node) => ({
    node,
    name: node.name,
    host: `${node.host.Name} #${node.host.Id}`,
    project: node.stack || '',
    service: node.serviceName || '',
    state:
      node.driver ||
      node.state ||
      node.status ||
      (node.kind === 'container'
        ? ''
        : [node.summary, node.activity?.caption].filter(Boolean).join('\n')),
    image: node.image || '',
    networks:
      (node.subnets || ips.get(node.key))?.join('\n') || node.networkMode || '',
    ports: node.ports?.join('\n') || '',
  }));
}

export function TopologyInventory({
  nodes,
  edges,
  selected,
  onSelect,
}: Selection & {
  nodes: TopologyNode[];
  selected?: TopologyNode;
}) {
  const [sort, setSort] = useState<{ key: SortColumn; desc: boolean }>({
    key: 'name',
    desc: false,
  });
  const [page, setPage] = useState(0);
  const rows = useMemo(
    () =>
      inventoryRows(nodes, edges).sort(
        (a, b) =>
          (sort.desc ? -1 : 1) * comparer.compare(a[sort.key], b[sort.key]) ||
          a.node.key.localeCompare(b.node.key)
      ),
    [nodes, edges, sort]
  );
  const pages = Math.max(1, Math.ceil(rows.length / pageSize));
  const current = Math.min(page, pages - 1);
  const start = current * pageSize;
  const SortIcon = sort.desc ? ArrowDown : ArrowUp;
  return (
    <div className={styles.inventory}>
      <div className={styles.pager}>
        <span aria-live="polite">
          {rows.length ? start + 1 : 0}–
          {Math.min(start + pageSize, rows.length)} of {rows.length} resources
        </span>
        <button
          type="button"
          disabled={current === 0}
          onClick={() => setPage(current - 1)}
        >
          Previous
        </button>
        <button
          type="button"
          disabled={current + 1 === pages}
          onClick={() => setPage(current + 1)}
        >
          Next
        </button>
      </div>
      <div className={styles.scroll}>
        <table aria-label="Resource inventory">
          <thead>
            <tr>
              {keys.map((key) => (
                <th
                  key={key}
                  scope="col"
                  aria-sort={
                    sort.key !== key
                      ? 'none'
                      : sort.desc
                        ? 'descending'
                        : 'ascending'
                  }
                >
                  <button
                    type="button"
                    onClick={() => {
                      setPage(0);
                      setSort({ key, desc: sort.key === key && !sort.desc });
                    }}
                  >
                    {columns[key]}
                    {sort.key === key && <SortIcon size={14} />}
                  </button>
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.slice(start, start + pageSize).map((row) => (
              <tr
                key={row.node.key}
                data-selected={selected?.key === row.node.key}
              >
                <th scope="row">
                  <button type="button" onClick={() => onSelect(row.node)}>
                    {row.name}
                  </button>
                  <small>
                    {row.node.kind}
                    {row.node.oneOff ? ' · one-off' : ''}
                  </small>
                </th>
                {keys.slice(1).map((key) => (
                  <td key={key}>{row[key] || '—'}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
