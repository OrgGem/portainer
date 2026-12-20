import {
  useEffect,
  useRef,
  useMemo,
  useState,
  PointerEvent as ReactPointerEvent,
} from 'react';
import {
  Activity,
  Boxes,
  ChevronDown,
  ChevronsUpDown,
  Layers,
  Maximize,
  Minus,
  PanelLeft,
  Pin,
  Plus,
  RotateCcw,
  Server,
  Undo2,
} from 'lucide-react';

import type { TopologyEdge } from './topology';
import type { Layout, Point } from './topologyLayout';
import { layer, layers, stackKey, VisibleNode } from './topologyView';
import { hostKey, usePositions, useTopologyLayout } from './useTopologyLayout';
import { resourceTypes } from './resourceTypes';
import styles from './TopologyCanvas.module.css';
import common from './NetworkMap.module.css';

type Props = {
  storageKey: string;
  nodes: VisibleNode[];
  edges: TopologyEdge[];
  grouped: boolean;
  selected?: VisibleNode;
  onFold: (key: string) => void;
  onSelect: (node?: VisibleNode) => void;
};
const origin = { x: 0, y: 0 };
const tint = {
  membership: '#488ce0',
  dependency: '#9460da',
  declared: '#d77d19',
  manual: '#d84d8a',
  overlay: '#079883',
  namespace: '#0896a8',
  traffic: '#e15a47',
  storage: '#857044',
  logs: '#139d9a',
  observed: 'var(--observed)',
};

export function TopologyCanvas({
  storageKey,
  nodes,
  edges,
  grouped,
  selected,
  onSelect,
  onFold,
}: Props) {
  const viewport = useRef<HTMLDivElement>(null);
  const [size, resize] = useState({ width: 900, height: 550 });
  const [outline, setOutline] = useState(false);
  const [zoom, setZoom] = useState<number>();
  const [pan, setPan] = useState(origin);
  const [moving, setMoving] = useState<{ key: string; delta: Point }>();
  const pointer = useRef<{
    id: number;
    key?: string;
    start: Point;
    pan: Point;
    dragged: boolean;
  }>();
  const suppress = useRef(false);
  const prefs = usePositions(storageKey);
  const { layout, base, loading, fallback } = useTopologyLayout(
    nodes,
    edges,
    grouped,
    prefs
  );
  const badges = useMemo(() => linkCounts(layout, edges), [layout, edges]);
  const addresses = useMemo(() => {
    const result = new Map<string, string[]>();
    if (!grouped)
      edges.forEach((e) => {
        if (layer(e) !== 'membership' || !e.detail) return;
        const list = result.get(e.from.key) || [];
        list.push(e.detail);
        result.set(e.from.key, list);
      });
    return result;
  }, [grouped, edges]);
  const fit = Math.min(
    (size.width - 12) / layout.width,
    (size.height - 12) / layout.height,
    1.15
  );
  const scale = zoom ?? Math.max(0.42, fit);
  const offset = {
    x: Math.max(6, (size.width - layout.width * scale) / 2) + pan.x,
    y: Math.max(6, (size.height - layout.height * scale) / 2) + pan.y,
  };
  const [center, setCenter] = useState<string>();
  function reset() {
    setZoom(undefined);
    setPan(origin);
    setCenter(undefined);
  }
  function magnify(value: number) {
    const next = Math.max(0.1, Math.min(2.5, value));
    const ratio = next / scale;
    setPan({
      x:
        size.width / 2 -
        (size.width / 2 - offset.x) * ratio -
        Math.max(6, (size.width - layout.width * next) / 2),
      y:
        size.height / 2 -
        (size.height / 2 - offset.y) * ratio -
        Math.max(6, (size.height - layout.height * next) / 2),
    });
    setZoom(next);
  }
  useEffect(() => {
    const el = viewport.current;
    if (!el || typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(([entry]) => {
      const { width, height } = entry.contentRect;
      if (width && height) resize({ width, height });
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  // Recenter on navigation or a new structural layout, never for a stats update.
  const lastBase = useRef(base);
  useEffect(() => {
    const change = lastBase.current !== base;
    const id = center || selected?.key;
    const box = id && layout.nodes[id];
    const frame = window.requestAnimationFrame(() => {
      if (change) {
        lastBase.current = base;
        reset();
      }
      if (!box || loading) return;
      const point = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
      const x = point.x * scale + offset.x;
      const y = point.y * scale + offset.y;
      if (
        center ||
        x < 100 ||
        y < 40 ||
        x > size.width - 100 ||
        y > size.height - 40
      ) {
        const next = Math.max(change ? fit : scale, 0.9);
        setZoom(next);
        setPan({
          x:
            size.width / 2 -
            point.x * next -
            Math.max(6, (size.width - layout.width * next) / 2),
          y:
            size.height / 2 -
            point.y * next -
            Math.max(6, (size.height - layout.height * next) / 2),
        });
        setCenter(undefined);
      }
    });
    return () => window.cancelAnimationFrame(frame);
    // Pan, zoom and drag updates must not trigger recentering.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selected?.key, center, loading, base, size]);

  function start(event: ReactPointerEvent<HTMLDivElement>) {
    if (event.button !== 0 || !event.isPrimary) return;
    const button = (event.target as Element).closest('button');
    const key = button?.dataset.key;
    if (button && !key) return;
    suppress.current = false;
    pointer.current = {
      id: event.pointerId,
      key,
      start: { x: event.clientX, y: event.clientY },
      pan,
      dragged: false,
    };
    (button || event.currentTarget).setPointerCapture?.(event.pointerId);
  }
  function drag(event: ReactPointerEvent<HTMLDivElement>) {
    const current = pointer.current;
    if (!current || current.id !== event.pointerId) return;
    const x = event.clientX - current.start.x;
    const y = event.clientY - current.start.y;
    if (!current.dragged && Math.hypot(x, y) < 5) return;
    current.dragged = true;
    if (current.key)
      setMoving({ key: current.key, delta: { x: x / scale, y: y / scale } });
    else setPan({ x: current.pan.x + x, y: current.pan.y + y });
  }
  function end(event: ReactPointerEvent<HTMLDivElement>) {
    const current = pointer.current;
    if (!current || current.id !== event.pointerId) return;
    pointer.current = undefined;
    suppress.current = current.dragged;
    setMoving(undefined);
    const box = current.key && layout.nodes[current.key];
    if (current.dragged && current.key && box) {
      prefs.pin(current.key, {
        x: box.x + (event.clientX - current.start.x) / scale,
        y: box.y + (event.clientY - current.start.y) / scale,
      });
    }
  }
  const environments = new Map(nodes.map((n) => [hostKey(n), n.host]));
  const stacks = new Map<string, VisibleNode>();
  if (grouped)
    nodes.forEach((n) => {
      const key = stackKey(n);
      if (key && !n.folded) stacks.set(key, n);
    });
  // Access logs identify the route. Only a single configured listener has
  // an unambiguous inbound path. Outgoing paths remain configuration.
  const observedLinks = edges.filter((edge) => {
    const measurement = edge.to.activity?.measurement;
    return (
      edge.kind === 'traffic' &&
      edge.from.kind === 'listener' &&
      !!measurement?.row.Count &&
      !measurement.multipleListeners
    );
  });
  const activePaths = new Set(observedLinks);
  const adjacent = new Set([selected?.key]);
  edges.forEach((e) => {
    if (selected && (e.from === selected || e.to === selected)) {
      adjacent.add(e.from.key);
      adjacent.add(e.to.key);
    }
  });
  function pick(n: VisibleNode) {
    if (n.folded) onFold(n.folded);
    else onSelect(n === selected ? undefined : n);
  }
  return (
    <div className={styles.shell}>
      <div className={styles.tools}>
        <button
          type="button"
          aria-pressed={outline}
          onClick={() => setOutline(!outline)}
        >
          <PanelLeft size={15} /> Explorer
        </button>
        <button
          type="button"
          title="Use ELK to arrange cards and route links"
          aria-pressed={prefs.advanced}
          onClick={prefs.toggleLayout}
        >
          Auto layout
        </button>
        <button
          type="button"
          title="Change layout direction and clear pins"
          onClick={prefs.rotate}
        >
          <ChevronsUpDown size={14} />
          {prefs.direction === 'RIGHT' ? 'Left to right' : 'Top to bottom'}
        </button>
        <button type="button" disabled={!prefs.canUndo} onClick={prefs.undo}>
          <Undo2 size={14} />
          Undo
        </button>
        <button
          type="button"
          disabled={!Object.keys(prefs.pins).length}
          onClick={prefs.reset}
        >
          <RotateCcw size={14} />
          Reset pins
        </button>
        {selected && (
          <button
            type="button"
            onClick={() =>
              prefs.pin(
                selected.key,
                prefs.pins[selected.key]
                  ? undefined
                  : layout.nodes[selected.key]
              )
            }
          >
            <Pin size={14} />
            {prefs.pins[selected.key] ? 'Unpin' : 'Pin'}
          </button>
        )}
        <div className={styles.scale}>
          <button
            type="button"
            aria-label="Zoom out"
            onClick={() => magnify(scale / 1.2)}
          >
            <Minus size={14} />
          </button>
          <button type="button" title="Actual size" onClick={() => magnify(1)}>
            {Math.round(scale * 100)}%
          </button>
          <button
            type="button"
            aria-label="Zoom in"
            onClick={() => magnify(scale * 1.2)}
          >
            <Plus size={14} />
          </button>
          <button
            type="button"
            onClick={() => {
              reset();
              setZoom(Math.max(0.01, fit));
            }}
          >
            <Maximize size={14} /> Fit
          </button>
        </div>
      </div>
      <div className={styles.grid}>
        {outline && (
          <nav className={styles.outline} aria-label="Topology explorer">
            {Array.from(environments, ([key, host]) => {
              const groups = new Map<string, VisibleNode[]>();
              nodes
                .filter((n) => hostKey(n) === key)
                .forEach((n) => {
                  const id = n.stack || resourceTypes[n.kind].group;
                  const members = groups.get(id) || [];
                  members.push(n);
                  groups.set(id, members);
                });
              return (
                <div key={key}>
                  <strong>
                    <Server size={14} /> {host.Name} #{host.Id}
                  </strong>
                  {Array.from(groups, ([name, items]) => (
                    <details key={name} open>
                      <summary>{name}</summary>
                      {items.map((n) => (
                        <button
                          type="button"
                          key={n.key}
                          aria-pressed={n === selected}
                          onClick={() => {
                            if (n.folded) onFold(n.folded);
                            else {
                              onSelect(n);
                              setCenter(n.key);
                            }
                          }}
                        >
                          {n.name}
                        </button>
                      ))}
                    </details>
                  ))}
                </div>
              );
            })}
          </nav>
        )}
        <div
          className={styles.window}
          ref={viewport}
          aria-busy={loading}
          onPointerDown={start}
          onPointerMove={drag}
          onPointerUp={end}
          onPointerCancel={() => {
            pointer.current = undefined;
            setMoving(undefined);
          }}
        >
          <div
            className={styles.drawing}
            style={{
              transform: `translate(${offset.x}px, ${offset.y}px) scale(${scale})`,
            }}
          >
            {Array.from(environments, ([id, host]) => (
              <div
                key={id}
                style={position(layout.groups[id])}
                className={styles.frame}
              >
                <div>
                  <Server size={17} />
                  <strong>{host.Name}</strong>
                  <small>
                    #{host.Id} · {host.Type === 2 ? 'Agent' : 'Docker'}
                  </small>
                </div>
              </div>
            ))}
            {Array.from(stacks, ([id, n]) => (
              <div
                key={id}
                className={styles.stack}
                style={position(layout.groups[id])}
              >
                <button
                  type="button"
                  aria-label={`Collapse ${n.stack}`}
                  onClick={() => onFold(id)}
                >
                  <ChevronDown size={14} />
                  <Layers size={16} />
                  <strong>{n.stack}</strong>
                </button>
              </div>
            ))}
            <svg width={layout.width} height={layout.height} aria-hidden="true">
              <defs>
                {Object.entries(tint).map(([kind, color]) => (
                  <marker
                    id={`topology-${kind}`}
                    key={kind}
                    viewBox="0 0 10 10"
                    refX="10"
                    refY="5"
                    markerWidth="9"
                    markerHeight="9"
                    markerUnits="userSpaceOnUse"
                    orient="auto"
                  >
                    <path d="M0 0L10 5L0 10Z" fill={color} />
                  </marker>
                ))}
              </defs>
              {edges.map((edge, i) => {
                const key = `link:${i}`;
                const kind = layer(edge);
                const related = edge.from === selected || edge.to === selected;
                const observed = activePaths.has(edge);
                return (
                  <path
                    key={key}
                    opacity={!selected || related ? 1 : 0.21}
                    fill="none"
                    strokeWidth={observed ? 4 : related ? 3 : 2}
                    data-observed={observed || undefined}
                    strokeLinejoin="round"
                    className={common[kind]}
                    markerEnd={
                      kind === 'membership' ||
                      kind === 'overlay' ||
                      kind === 'namespace'
                        ? undefined
                        : `url(#topology-${observed ? 'observed' : kind})`
                    }
                    d={layout.edges[key]}
                  >
                    <title>
                      {layers[kind]} · {edge.from.name} → {edge.to.name}
                      {observed && ' · ' + edge.to.activity?.caption}
                    </title>
                  </path>
                );
              })}
              {badges.map(({ key, point, count, kind }) => (
                <g key={key} transform={`translate(${point.x} ${point.y})`}>
                  <rect
                    x="-15"
                    y="-9"
                    width={30}
                    height={18}
                    rx="6"
                    stroke={tint[kind]}
                    fill="var(--paper)"
                  />
                  <text
                    fill="currentColor"
                    textAnchor="middle"
                    y="4"
                    fontSize="11"
                    fontWeight={600}
                  >
                    ×{count}
                  </text>
                </g>
              ))}
            </svg>
            {nodes.map((n) => {
              const box = layout.nodes[n.key];
              const delta = moving?.key === n.key ? moving.delta : origin;
              const Icon = n.folded
                ? Layers
                : n.members
                  ? Boxes
                  : resourceTypes[n.kind].Icon;
              const ips = addresses.get(n.key);
              const published = n.ports?.find((port) => port.includes('→'));
              const caption = n.folded
                ? `Expand · ${n.members?.length} containers`
                : n.members && grouped
                  ? `${n.members.filter((m) => m.running).length} of ${n.members.length} running`
                  : ips?.join(' · ') || n.summary;
              const last =
                n.kind === 'network'
                  ? [
                      n.gateways?.length
                        ? `GW ${n.gateways.join(', ')}`
                        : n.scope,
                      n.internal && 'Internal',
                    ]
                      .filter(Boolean)
                      .join(' · ')
                  : n.oneOff
                    ? 'One-off'
                    : published ||
                      n.ports?.[0] ||
                      n.image ||
                      n.networkMode ||
                      (n.kind !== 'container' ? n.details[0] : undefined);
              return (
                <button
                  key={n.key}
                  className={styles.card}
                  type="button"
                  data-key={n.key}
                  data-muted={!!selected && !adjacent.has(n.key)}
                  data-network={n.kind === 'network'}
                  data-kind={n.kind}
                  data-observed={
                    !!n.activity?.measurement?.row.Count || undefined
                  }
                  data-dragging={moving?.key === n.key}
                  aria-pressed={selected === n}
                  aria-label={
                    n.folded
                      ? `Expand ${n.name}`
                      : `${n.host.Name} ${n.members ? 'service' : n.kind} ${n.name}`
                  }
                  title={[
                    n.name,
                    caption,
                    last,
                    n.activity?.caption,
                    n.activity?.message,
                  ]
                    .filter(Boolean)
                    .join(' · ')}
                  style={{
                    ...position(box),
                    transform: `translate(${delta.x}px,${delta.y}px)`,
                  }}
                  onClick={(e) => {
                    if (!suppress.current || e.detail === 0) pick(n);
                  }}
                  onFocus={(e) => {
                    if (
                      e.currentTarget.matches(':focus-visible') &&
                      !n.folded
                    ) {
                      setCenter(n.key);
                    }
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Escape') onSelect();
                    const step = (
                      {
                        ArrowLeft: [-1, 0],
                        ArrowRight: [1, 0],
                        ArrowUp: [0, -1],
                        ArrowDown: [0, 1],
                      } as Record<string, number[]>
                    )[e.key];
                    if (e.altKey && step) {
                      e.preventDefault();
                      prefs.pin(n.key, {
                        x: box.x + step[0] * 16,
                        y: box.y + step[1] * 16,
                      });
                    }
                  }}
                >
                  <div>
                    <Icon size={17} />
                    <strong>
                      {n.name.length > 19
                        ? `${n.name.slice(0, 8)}…${n.name.slice(-10)}`
                        : n.name}
                    </strong>
                    {prefs.pins[n.key] && <Pin size={13} />}
                    {n.kind === 'container' && !n.folded && (
                      <span className={styles.dot} data-running={n.running} />
                    )}
                  </div>
                  <small>{caption}</small>
                  {n.activity ? (
                    <small className={styles.sample}>
                      <Activity size={13} /> {n.activity.caption}
                    </small>
                  ) : (
                    last && <small>{last}</small>
                  )}
                </button>
              );
            })}
          </div>
        </div>
      </div>
      <div className={styles.hint} role="status">
        {!!activePaths.size && (
          <span className={styles.observedKey}>Observed at route</span>
        )}
        {prefs.temporary
          ? 'Browser storage unavailable. Position changes are temporary.'
          : loading
            ? 'Arranging diagram…'
            : fallback
              ? 'Basic layout · Automatic routing unavailable.'
              : 'Drag a card to pin it, or use Alt + arrow keys. Drag the background to pan.'}
      </div>
    </div>
  );
}

function position({
  x,
  y,
  width,
  height,
}: {
  x: number;
  y: number;
  width: number;
  height: number;
}) {
  return { left: x, top: y, width, height };
}

// Place counts on long straight segments only. The inspector always holds
// the full evidence when the diagram does not have enough room for a label.
function linkCounts(layout: Layout, edges: TopologyEdge[]) {
  const occupied = Object.values(layout.nodes);
  return edges.flatMap((edge, index) => {
    const count = edge.count || 1;
    if (count < 2) return [];
    const key = `link:${index}`;
    const routes = layout.routes?.[key] || [];
    for (const points of routes) {
      for (let j = 1; j < points.length; j += 1) {
        const a = points[j - 1];
        const b = points[j];
        const length = Math.abs(a.x - b.x) + Math.abs(a.y - b.y);
        const point = { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
        if (
          length >= 52 &&
          !occupied.some(
            (box) =>
              point.x + 17 > box.x &&
              point.x - 17 < box.x + box.width &&
              point.y + 11 > box.y &&
              point.y - 11 < box.y + box.height
          )
        ) {
          occupied.push({
            x: point.x - 15,
            y: point.y - 9,
            width: 30,
            height: 18,
          });
          return [
            {
              key,
              point,
              count: count > 99 ? '99+' : String(count),
              kind: layer(edge),
            },
          ];
        }
      }
    }
    return [];
  });
}
