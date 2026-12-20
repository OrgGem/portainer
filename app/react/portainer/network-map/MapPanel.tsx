import { useEffect, useMemo, useState, useRef } from 'react';
import {
  Boxes,
  Cable,
  Expand,
  Link2,
  List,
  Network,
  Search,
  Shrink,
  Table2,
  Waypoints,
  X,
} from 'lucide-react';

import {
  Edge,
  Host,
  filterGraph,
  Inventory,
  isCrossHost,
  kinds,
  linksLabel,
  Resource,
} from './graph';
import type { Diagram } from './diagram';
import { DiagramExport } from './DiagramExport';
import { filteredExport } from './diagramGraph';
import { InfrastructureView } from './InfrastructureView';
import { MapSources } from './MapSources';
import type { MapLayers } from './useMapLayers';
import { MapCanvas, GraphProps } from './MapCanvas';
import { ManualLinks, useManualLinks } from './ManualLinks';
import { projectTopology, TopologyNode } from './topology';
import { TopologyCanvas } from './TopologyCanvas';
import { TopologyDetails, TopologyInventory } from './TopologyDetails';
import {
  foldStacks,
  layer,
  Layer,
  layers,
  neighborhood,
  Scope,
  stackKey,
  projectLinks,
} from './topologyView';
import styles from './NetworkMap.module.css';

const views = [
  ['stacks', 'Stacks', Boxes],
  ['networks', 'Networks', Network],
  ['infrastructure', 'Infrastructure', Cable],
  ['inventory', 'Inventory', Table2],
  ['map', 'Map', Waypoints],
  ['list', 'List', List],
] as const;

type View = (typeof views)[number][0];

function count(value: number, singular: string) {
  return [value, singular + (value === 1 ? '' : 's')].join(' ');
}

function toggle<T>(values: Set<T>, item: T) {
  const result = new Set(values);
  if (!result.delete(item)) result.add(item);
  return result;
}

export function MapPanel({
  inventories,
  userId,
  updated,
  initialFocus,
  controls,
  hosts = inventories.map((i) => i.host),
  initialDiagram,
  onOpen,
  onInfrastructure,
  onDirty,
}: {
  hosts?: Host[];
  initialDiagram?: Diagram;
  onOpen?: (doc: Diagram) => void;
  onDirty?: (dirty: boolean) => void;
  onInfrastructure?: (active: boolean) => void;
  inventories: Inventory[];
  userId: number;
  updated: number;
  initialFocus?: string;
  controls?: MapLayers;
}) {
  const panel = useRef<HTMLElement>(null);
  const [expanded, setExpanded] = useState(false);
  // Portainer disables the browser Fullscreen API. Expand in place so the
  // canvas keeps its selection, zoom and undo history across both sizes.
  useEffect(() => {
    if (!expanded || !panel.current) return undefined;
    const inactive: Element[] = [];
    let current = panel.current;
    while (current !== document.body && current.parentElement) {
      const parent = current.parentElement;
      Array.from(parent.children).forEach((child) => {
        if (child !== current && !child.hasAttribute('inert')) {
          inactive.push(child);
          child.setAttribute('inert', '');
        }
      });
      current = parent;
    }
    function onEscape(event: KeyboardEvent) {
      if (
        event.key === 'Escape' &&
        !document.querySelector('dialog[open], [data-reach-dialog-overlay]')
      ) {
        event.stopPropagation();
        setExpanded(false);
      }
    }
    document.addEventListener('keydown', onEscape, true);
    return () => {
      document.removeEventListener('keydown', onEscape, true);
      inactive.forEach((child) => child.removeAttribute('inert'));
    };
  }, [expanded]);
  const { links, update, unsaved } = useManualLinks(userId);
  const resources = useMemo(
    () => inventories.flatMap((i) => i.nodes),
    [inventories]
  );
  const [project, setProject] = useState(() =>
    initialFocus?.startsWith('project/') ? initialFocus.slice(8) : ''
  );
  const [view, setView] = useState<View>(() => {
    if (initialDiagram || !inventories.length) return 'infrastructure';
    if (initialFocus && !project) return 'networks';
    return project || resources.some((n) => n.stack) ? 'stacks' : 'map';
  });
  useEffect(
    () => onInfrastructure?.(view === 'infrastructure'),
    [view, onInfrastructure]
  );
  const [visited, setVisited] = useState(view === 'infrastructure');
  const [focus, setFocus] = useState(() =>
    initialFocus && !project && inventories[0]
      ? `${inventories[0].host.Id}/${initialFocus}`
      : ''
  );
  const [editing, setEditing] = useState(false);
  const [search, setSearch] = useState('');
  const [cross, setCross] = useState(false);
  const [unused, setUnused] = useState(
    view === 'inventory' || !!initialFocus?.startsWith('network/')
  );
  const [scope, setScope] = useState<Scope>('all');
  const [hidden, setHidden] = useState(new Set<Layer>());
  const [folded, setFolded] = useState(new Set<string>());
  const projection = view === 'stacks' ? 'stacks' : 'networks';
  const graph = useMemo(
    () => projectTopology(inventories, links, projection),
    [inventories, links, projection]
  );
  const filtered = useMemo(() => {
    const edges = graph.edges.filter((e) => !hidden.has(layer(e)));
    let nodes = graph.nodes.filter((n) => {
      if (n.kind === 'volume' || n.kind === 'bind')
        return !hidden.has('storage');
      if (n.kind === 'collector' || n.kind === 'destination')
        return !hidden.has('logs');
      if (n.kind === 'listener' || n.kind === 'route' || n.kind === 'external')
        return !hidden.has('traffic');
      return true;
    });
    if (project) {
      function inside(n: Resource) {
        return n.project === project;
      }
      const attached = projectLinks(edges, project);
      const include = new Set(attached.flatMap((e) => [e.from.key, e.to.key]));
      nodes = nodes.filter((n) => inside(n) || include.has(n.key));
      return filterGraph({ nodes, edges: attached }, search, cross, unused);
    }
    return filterGraph({ nodes, edges }, search, cross, unused);
  }, [graph, hidden, project, search, cross, unused]);
  const scoped = useMemo(
    () => neighborhood(filtered.nodes, filtered.edges, focus, scope),
    [filtered, focus, scope]
  );
  const { nodes, edges } = useMemo(
    () =>
      view === 'stacks'
        ? foldStacks(scoped.nodes, scoped.edges, folded)
        : scoped,
    [scoped, folded, view]
  );
  const exportGraph = useMemo(
    () => filteredExport({ nodes, edges }),
    [nodes, edges]
  );
  const selected = nodes.find((n) => n.key === focus);
  const large = nodes.length > 160 || edges.length > 400;
  const showList = view === 'list' || (large && view !== 'inventory');
  const grouped = view === 'stacks' || view === 'networks';
  const storageKey = `network-map.positions.${window.location.pathname}.${userId}.${inventories
    .map((i) => i.host.Id)
    .sort()
    .join('-')}.${view}`;
  const repeatedIDs = useMemo(() => {
    const ids = new Set<string>();
    return resources.some((n) => {
      if (n.kind !== 'container') return false;
      if (ids.has(n.id)) return true;
      ids.add(n.id);
      return false;
    });
  }, [resources]);
  const containers = new Set(
    scoped.nodes
      .filter((n) => n.kind === 'container')
      .flatMap((n) => (n.members || [n]).map((m) => m.key))
  ).size;
  function select(node?: TopologyNode & { folded?: string }) {
    if (node?.folded) {
      setFolded(toggle(folded, node.folded));
      return;
    }
    setFocus(node?.key || '');
    if (!node) setScope('all');
  }
  function reveal(n: Resource) {
    setView('networks');
    setCross(false);
    setProject('');
    setSearch('');
    setScope('one');
    setHidden(new Set());
    if (n.kind === 'network') setUnused(true);
    select(n);
  }
  function revealRoute(hostId: number, routeId: string) {
    const route = resources.find(
      (n) => n.kind === 'route' && n.host.Id === hostId && n.id === routeId
    );
    if (!route) return;
    setView('stacks');
    setCross(false);
    setProject('');
    setSearch('');
    setFolded(new Set());
    setScope('two');
    setHidden(new Set());
    select(route);
  }
  function switchView(next: View) {
    const n = selected?.members?.[0] || selected;
    if (next === view) return;
    if (next === 'infrastructure') setVisited(true);
    setView(next);
    setFolded(new Set());
    if (next === 'inventory') setUnused(true);
    setScope('all');
    setFocus(
      next === 'stacks' && n?.service
        ? `${n.host.Id}/service/${n.project}/${n.serviceName}`
        : n?.key || ''
    );
  }
  function fold(key: string) {
    if (selected && stackKey(selected) === key) select();
    setFolded(toggle(folded, key));
  }
  return (
    <section
      className={styles.panel}
      ref={panel}
      role={expanded ? 'dialog' : undefined}
      aria-modal={expanded || undefined}
      aria-label="Network map"
    >
      <div className={styles.bar}>
        {view === 'infrastructure' ? (
          <strong>Infrastructure · {count(hosts.length, 'environment')}</strong>
        ) : (
          <>
            <strong>{count(containers, 'container')}</strong>
            <strong>
              {count(
                scoped.nodes.filter((n) => n.kind === 'network').length,
                'network'
              )}
            </strong>
            <strong>
              {count(
                edges.filter(isCrossHost).length,
                'cross-environment link'
              )}
            </strong>
          </>
        )}
        <span className={styles.time}>
          Updated {new Date(updated).toLocaleTimeString()}
        </span>
        <div className={styles.switch}>
          {views.map(([id, label, Icon]) => (
            <button
              key={id}
              type="button"
              aria-pressed={view === id}
              onClick={() => switchView(id)}
            >
              <Icon size={15} />
              {label}
            </button>
          ))}
        </div>
        <button
          type="button"
          aria-label="Toggle full screen"
          aria-pressed={expanded}
          title={expanded ? 'Exit full screen (Esc)' : 'Full screen'}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? <Shrink size={15} /> : <Expand size={15} />}
        </button>
      </div>
      {visited && (
        <div hidden={view !== 'infrastructure'}>
          <InfrastructureView
            active={view === 'infrastructure'}
            initial={initialDiagram}
            hosts={hosts}
            inventories={inventories}
            localLinks={links}
            userId={userId}
            onDirty={onDirty}
            onOpen={onOpen}
            onReveal={reveal}
          />
        </div>
      )}
      {view !== 'infrastructure' && (
        <>
          {controls && (
            <MapSources controls={controls} onSelect={revealRoute} />
          )}
          <div className={styles.bar}>
            <label className={styles.search}>
              <Search size={16} />
              <input
                type="search"
                placeholder="Search stack, container, network, IP or port"
                aria-label="Search map"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
            </label>
            {!!project && (
              <button
                type="button"
                title="Clear project filter"
                onClick={() => setProject('')}
              >
                {project}
                <X size={14} />
              </button>
            )}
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
              <Link2 size={15} />
              Manual links
            </button>
            <DiagramExport graph={exportGraph} />
          </div>
          {editing && (
            <ManualLinks
              nodes={resources.filter(
                (r) => r.kind === 'network' || r.kind === 'container'
              )}
              selected={selected?.members ? undefined : selected}
              links={links}
              update={update}
            />
          )}
          {unsaved && (
            <p role="alert" className={styles.notice}>
              Browser storage unavailable. Manual link changes are temporary.
            </p>
          )}
          {repeatedIDs && (
            <div className={styles.notice}>
              Some environments report the same container IDs. Counts are per
              connection and may include the same Docker host twice.
            </div>
          )}
          {graph.missing > 0 && (
            <p className={styles.notice}>
              {count(graph.missing, 'unresolved reference')}. Check the selected
              environments, network IDs and Docker labels.
            </p>
          )}
          {large && view !== 'inventory' && (
            <p className={styles.notice}>
              Showing the list for this large map. Narrow the search to draw up
              to 160 resources and 400 links.
            </p>
          )}
          {!!focus && !graph.nodes.some((n) => n.key === focus) && (
            <div className={styles.notice}>
              Selected resource unavailable.{' '}
              <button type="button" onClick={() => select()}>
                Clear selection
              </button>
            </div>
          )}
          <div className={styles.legend}>
            {(Object.keys(layers) as Layer[])
              .filter(
                (key) =>
                  !['namespace', 'storage', 'traffic', 'logs'].includes(key) ||
                  graph.edges.some((e) => layer(e) === key)
              )
              .map((key) => (
                <label key={key}>
                  <input
                    type="checkbox"
                    checked={!hidden.has(key)}
                    onChange={() => setHidden(toggle(hidden, key))}
                  />
                  <svg width="22" height="8" aria-hidden="true">
                    <path
                      d="M 0 4 H 22"
                      strokeWidth="3"
                      className={styles[key]}
                    />
                  </svg>
                  {layers[key]}
                </label>
              ))}
            {selected && (
              <select
                className={styles.refresh}
                aria-label="Focus scope"
                value={scope}
                onChange={(e) => setScope(e.target.value as Scope)}
              >
                <option value="all">All resources</option>
                <option value="one">One hop</option>
                <option value="two">Two hops</option>
                <option value="impact">Potential impact</option>
              </select>
            )}
            {!!folded.size && (
              <button type="button" onClick={() => setFolded(new Set())}>
                Expand all
              </button>
            )}
          </div>
          {scope === 'impact' && selected && (
            <p className={styles.notice}>
              Following incoming Compose dependencies, Docker labels and applied
              HAProxy routes. Network membership alone does not imply
              dependency.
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
                {view === 'inventory' ? (
                  <TopologyInventory
                    nodes={nodes}
                    edges={edges}
                    selected={selected}
                    onSelect={reveal}
                  />
                ) : showList ? (
                  <LinkTable
                    nodes={nodes}
                    edges={edges}
                    selected={selected}
                    onSelect={select}
                  />
                ) : grouped ? (
                  <TopologyCanvas
                    key={storageKey}
                    storageKey={storageKey}
                    grouped={view === 'stacks'}
                    nodes={nodes}
                    edges={edges}
                    selected={selected}
                    onSelect={select}
                    onFold={fold}
                  />
                ) : (
                  <MapCanvas
                    nodes={nodes}
                    edges={edges}
                    selected={selected}
                    userId={userId}
                    onSelect={(n) => select(n === selected ? undefined : n)}
                  />
                )}
              </div>
              {selected && view !== 'inventory' && (
                <TopologyDetails
                  selected={selected}
                  edges={scoped.edges}
                  onSelect={(n) => {
                    const key = stackKey(n);
                    if (key && folded.has(key)) fold(key);
                    select(n);
                  }}
                  onReplica={reveal}
                  onClose={() => select()}
                />
              )}
            </div>
          )}
          <details className={styles.help}>
            <summary>
              How are configuration and observed traffic related?
            </summary>
            HAProxy shows the last applied revision. Observed counts completed
            requests and sessions in the managed gateway’s access logs within
            the selected window. It does not test reachability, confirm which
            replica handled a request or track direct container connections.
            Vector shows saved mappings, including drafts, and the last
            collector acknowledgement. Neither confirms delivery. Only
            container-side bind targets are shown. Network membership comes from
            Docker. Matching Swarm overlay IDs indicate a shared network.
            Compose dependencies come from <code>depends_on</code>. To declare a
            link, add the Docker label <code>{linksLabel}</code> to a source
            container or network. Use a comma-separated list of targets such as{' '}
            <code>2/data/postgres</code> (environment ID, Compose project,
            service), <code>2/@container/db</code> or{' '}
            <code>2/@network/backend</code>. Select a resource to see its target
            address.
          </details>
        </>
      )}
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

function LinkTable({ nodes, edges, selected, onSelect }: GraphProps) {
  const [limit, setLimit] = useState(60);
  const connected = new Set(edges.flatMap((e) => [e.from, e.to]));
  const rows: Array<{
    from: Resource;
    to?: Resource;
    kind?: Edge['kind'];
    sharedNamespace?: boolean;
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
          {rows
            .slice(0, limit)
            .map(({ from, to, kind, detail, sharedNamespace }) => (
              <tr
                key={`${from.key}:${to?.key}:${kind}:${detail}`}
                data-active={
                  !!selected && (selected === from || selected === to)
                }
              >
                <td>
                  <ResourceButton node={from} select={onSelect} />
                </td>
                <td>
                  {sharedNamespace
                    ? layers.namespace
                    : kind
                      ? kinds[kind]
                      : 'No links'}
                </td>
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
