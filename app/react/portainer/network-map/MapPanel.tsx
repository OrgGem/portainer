import { useMemo, useState } from 'react';
import { ExternalLink, Link2, List, Search, Waypoints, X } from 'lucide-react';

import { Link } from '@@/Link';

import {
  connect,
  Edge,
  filterGraph,
  Inventory,
  isCrossHost,
  kinds,
  linksLabel,
  Resource,
} from './graph';
import { MapCanvas, GraphProps } from './MapCanvas';
import { ManualLinks, useManualLinks } from './ManualLinks';
import styles from './NetworkMap.module.css';

function count(value: number, singular: string) {
  return [value, singular + (value === 1 ? '' : 's')].join(' ');
}

export function MapPanel({
  inventories,
  userId,
  updated,
}: {
  inventories: Inventory[];
  userId: number;
  updated: number;
}) {
  const { links, update, unsaved } = useManualLinks(userId);
  const [editing, setEditing] = useState(false);
  const [search, setSearch] = useState('');
  const [cross, setCross] = useState(false);
  const [unused, setUnused] = useState(false);
  const [list, setList] = useState(false);
  const [focus, setFocus] = useState('');
  const graph = useMemo(
    () => connect(inventories, links),
    [inventories, links]
  );
  const { nodes, edges } = useMemo(
    () => filterGraph(graph, search, cross, unused),
    [graph, search, cross, unused]
  );
  const selected = nodes.find((n) => n.key === focus);
  const large = nodes.length > 160 || edges.length > 400;
  const showList = list || large;
  const containers = nodes.filter((n) => n.kind === 'container').length;
  function select(node: Resource) {
    setFocus(node.key === focus ? '' : node.key);
  }

  return (
    <section className={styles.panel}>
      <div className={styles.bar}>
        <strong>{count(containers, 'container')}</strong>
        <strong>{count(nodes.length - containers, 'network')}</strong>
        <strong>
          {count(edges.filter(isCrossHost).length, 'cross-environment link')}
        </strong>
        <span className={styles.time}>
          Updated {new Date(updated).toLocaleTimeString()}
        </span>
      </div>
      <div className={styles.bar}>
        <label className={styles.search}>
          <Search size={16} />
          <input
            type="search"
            placeholder="Search stack, container, network or IP"
            aria-label="Search map"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </label>
        <label>
          <input
            type="checkbox"
            checked={cross}
            onChange={(e) => setCross(e.target.checked)}
          />
          Cross-environment only
        </label>
        <label>
          <input
            type="checkbox"
            checked={unused}
            disabled={cross}
            onChange={(e) => setUnused(e.target.checked)}
          />
          Unused networks
        </label>
        <button
          type="button"
          aria-expanded={editing}
          onClick={() => setEditing(!editing)}
        >
          <Link2 size={15} /> Manual links
        </button>
        <div className={styles.switch}>
          <button
            type="button"
            disabled={large}
            aria-pressed={!showList}
            onClick={() => setList(false)}
          >
            <Waypoints size={15} />
            Map
          </button>
          <button
            type="button"
            aria-pressed={showList}
            onClick={() => setList(true)}
          >
            <List size={15} />
            List
          </button>
        </div>
      </div>
      {editing && (
        <ManualLinks
          nodes={graph.nodes}
          selected={selected}
          links={links}
          update={update}
        />
      )}
      {unsaved && (
        <p role="alert">
          Browser storage unavailable. Manual link changes are temporary.
        </p>
      )}
      {graph.missing > 0 && (
        <p className={styles.notice}>
          {count(graph.missing, 'unresolved reference')}. Check the selected
          environments, network IDs and Docker labels.
        </p>
      )}
      {large && (
        <p className={styles.notice}>
          Showing the list for this large map. Narrow the search to draw up to
          160 resources and 400 links.
        </p>
      )}
      {!nodes.length && (
        <div className={styles.empty}>
          <Waypoints size={30} />
          <strong>
            {cross
              ? 'No cross-environment links found'
              : 'No matching resources'}
          </strong>
          {cross
            ? 'Select both environments. Shared Swarm overlays, Docker labels and manual links can connect them.'
            : 'Try another search or include unused networks.'}
        </div>
      )}
      {!!nodes.length && (
        <div className={styles.workspace}>
          <div className={styles.surface}>
            {showList ? (
              <LinkTable
                key={JSON.stringify([search, cross, unused])}
                nodes={nodes}
                edges={edges}
                selected={selected}
                onSelect={select}
              />
            ) : (
              <MapCanvas
                nodes={nodes}
                edges={edges}
                selected={selected}
                userId={userId}
                onSelect={select}
              />
            )}
          </div>
          {selected && (
            <Inspector node={selected} edges={edges} select={select} />
          )}
        </div>
      )}
      <div className={styles.legend}>
        {Object.entries(kinds).map(([key, name]) => (
          <span key={key}>
            <svg width="24" height="8" aria-hidden="true">
              <path d="M 0 4 H 24" strokeWidth="3" className={styles[key]} />
            </svg>
            {name}
          </span>
        ))}
      </div>
      <details className={styles.help}>
        <summary>
          How are links identified? This map shows deployment metadata.
        </summary>
        The map does not measure live traffic or test reachability. Network
        membership comes from Docker. Matching Swarm overlay IDs indicate a
        shared network. Compose dependencies come from <code>depends_on</code>.
        To declare a link, add the Docker label <code>{linksLabel}</code> to a
        source container or network. Use a comma-separated list of targets such
        as <code>2/data/postgres</code> (environment ID, Compose project,
        service), <code>2/@container/db</code> or{' '}
        <code>2/@network/backend</code>. Select a resource to see its target
        address.
      </details>
    </section>
  );
}

function ResourceButton({
  node,
  select,
}: {
  node: Resource;
  select: (node: Resource) => void;
}) {
  return (
    <button
      className={styles.textButton}
      type="button"
      onClick={() => select(node)}
    >
      {node.host.Name} / {node.name}
    </button>
  );
}

function Inspector({
  node,
  edges,
  select,
}: {
  node: Resource;
  edges: Edge[];
  select: (node: Resource) => void;
}) {
  const adjacent = edges.filter((e) => e.from === node || e.to === node);

  return (
    <aside className={styles.inspector} aria-label="Resource details">
      <div className={styles.bar}>
        <strong>
          {node.host.Name} · {node.kind}
        </strong>
        <button
          type="button"
          aria-label="Close details"
          onClick={() => select(node)}
        >
          <X size={15} />
        </button>
      </div>
      <h4>{node.name}</h4>
      <div>{node.summary}</div>
      {node.nodeName && <div>Node · {node.nodeName}</div>}
      {node.details.map((detail) => (
        <div key={detail}>{detail}</div>
      ))}
      <Link
        to={
          node.kind === 'network'
            ? 'docker.networks.network'
            : 'docker.containers.container'
        }
        params={{
          endpointId: node.host.Id,
          id: node.id,
          nodeName: node.nodeName,
        }}
        data-cy="map-resource-details"
      >
        Open {node.kind} <ExternalLink size={13} />
      </Link>
      <strong>Label target</strong>
      <code>{node.service || node.address}</code>
      <strong>Visible links ({adjacent.length})</strong>
      {adjacent.map((e) => {
        const other = e.from === node ? e.to : e.from;
        const direction =
          e.kind === 'membership' || e.kind === 'overlay'
            ? '↔'
            : e.from === node
              ? '→'
              : '←';
        return (
          <div
            className={styles.relationship}
            key={`${e.from.key}:${e.to.key}:${e.kind}:${e.detail}`}
          >
            <div>
              {direction} {kinds[e.kind]}
            </div>
            <ResourceButton node={other} select={select} />
            {e.detail && <div>{e.detail}</div>}
          </div>
        );
      })}
    </aside>
  );
}

function LinkTable({ nodes, edges, selected, onSelect }: GraphProps) {
  const [limit, setLimit] = useState(60);
  const connected = new Set(edges.flatMap((e) => [e.from, e.to]));
  const rows: Array<{
    from: Resource;
    to?: Resource;
    kind?: Edge['kind'];
    detail: string;
  }> = [
    ...edges,
    ...nodes
      .filter((n) => !connected.has(n))
      .map((from) => ({ from, detail: from.summary })),
  ];
  return (
    <div className={styles.table}>
      <table>
        <thead>
          <tr>
            <th>Source</th>
            <th>Relationship</th>
            <th>Target</th>
            <th>IP / Details</th>
          </tr>
        </thead>
        <tbody>
          {rows.slice(0, limit).map(({ from, to, kind, detail }) => (
            <tr
              key={`${from.key}:${to?.key}:${kind}:${detail}`}
              data-active={!!selected && (selected === from || selected === to)}
            >
              <td>
                <ResourceButton node={from} select={onSelect} />
              </td>
              <td>{kind ? kinds[kind] : 'No links'}</td>
              <td>{to && <ResourceButton node={to} select={onSelect} />}</td>
              <td>{detail}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {rows.length > limit && (
        <button type="button" onClick={() => setLimit(limit + 60)}>
          Show more ({rows.length - limit} remaining)
        </button>
      )}
    </div>
  );
}
