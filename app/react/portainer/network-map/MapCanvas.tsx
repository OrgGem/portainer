import { useEffect, useMemo, useRef, useState } from 'react';
import { Box, Maximize, Minus, Network, Plus, Server } from 'lucide-react';

import { Edge, kinds, Resource } from './graph';
import styles from './NetworkMap.module.css';

const card = 174;
const middle = 66;
const margin = 40;
const lane = 2 * card + middle + margin * 2;
const gap = 86;
const step = 72;
const top = 100;

type Position = { x: number; y: number; left: boolean; lane: number };

function layout(nodes: Resource[]) {
  const hosts = Array.from(
    new Map(nodes.map((n) => [n.host.Id, n.host])).values()
  );
  const positions = new Map<Resource, Position>();
  const ordered: Resource[] = [];
  let rows = 0;
  hosts.forEach((host, index) => {
    const members = nodes.filter((n) => n.host.Id === host.Id);
    const networks = members.filter((n) => n.kind === 'network');
    const containers = members.filter((n) => n.kind === 'container');
    const count = Math.max(networks.length, containers.length);
    rows = Math.max(rows, count);
    const columns =
      index % 2 === 0 ? [networks, containers] : [containers, networks];
    columns.forEach((column, colIdx) => {
      const left = colIdx === 0;
      column
        .sort((a, b) => a.name.localeCompare(b.name))
        .forEach((node, i) => {
          ordered.push(node);
          positions.set(node, {
            x: index * (lane + gap) + margin + (left ? 0 : card + middle),
            y: top + step * (((i + 0.5) * count) / column.length),
            left,
            lane: index,
          });
        });
    });
  });
  return {
    hosts,
    positions,
    ordered,
    width: Math.max(lane, hosts.length * (lane + gap) - gap),
    height: top + rows * step + 14,
  };
}

// Route dependencies in the outer margin and distant links above the cards.
function path(a: Position, b: Position, index: number) {
  const offset = (index % 5) * 4;
  if (a.lane === b.lane && a.left === b.left) {
    const x = a.x + (a.left ? 0 : card);
    const bend = x + (a.left ? -1 : 1) * (20 + offset);
    return `M ${x} ${a.y} C ${bend} ${a.y}, ${bend} ${b.y}, ${x} ${b.y}`;
  }
  const facing = a.x > b.x ? a.left && !b.left : !a.left && b.left;
  if (a.lane === b.lane || (Math.abs(a.lane - b.lane) === 1 && facing)) {
    const x = a.x + (a.x < b.x ? card : 0);
    const end = b.x + (a.x < b.x ? 0 : card);
    const mid = (x + end) / 2;
    return `M ${x} ${a.y} C ${mid} ${a.y}, ${mid} ${b.y}, ${end} ${b.y}`;
  }
  const x = a.x + (a.left ? card : 0);
  const end = b.x + (b.left ? card : 0);
  const startTurn = x + (a.left ? 24 + offset : -24 - offset);
  const endTurn = end + (b.left ? 24 + offset : -24 - offset);
  const y = 72 + offset;
  return `M ${x} ${a.y} H ${startTurn} V ${y} H ${endTurn} V ${b.y} H ${end}`;
}

export type GraphProps = {
  nodes: Resource[];
  edges: Edge[];
  selected?: Resource;
  onSelect: (node: Resource) => void;
};

export function MapCanvas({ nodes, edges, selected, onSelect }: GraphProps) {
  const { hosts, positions, ordered, width, height } = useMemo(
    () => layout(nodes),
    [nodes]
  );
  const related = useMemo(
    () =>
      new Set(
        edges
          .filter((e) => selected === e.from || selected === e.to)
          .flatMap((e) => [e.from, e.to])
      ),
    [edges, selected]
  );
  const [scale, setScale] = useState<number | 'auto' | 'fit'>('auto');
  const [fit, setFit] = useState(1);
  const viewport = useRef<HTMLDivElement>(null);
  const drag = useRef<{ x: number; y: number }>();
  useEffect(() => {
    const el = viewport.current;
    if (!el || typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(([entry]) => {
      const box = entry.contentRect;
      if (box.width && box.height)
        setFit(
          Math.max(0.2, Math.min(1, box.width / width, box.height / height))
        );
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [width, height]);
  const zoom =
    typeof scale === 'number'
      ? scale
      : Math.max(fit, scale === 'auto' ? 0.7 : 0.2);
  const active = selected && positions.get(selected);
  useEffect(() => {
    const el = viewport.current;
    if (!el || !active) return;
    const x = active.x * zoom + 16;
    const y = active.y * zoom + 16;
    if (x < el.scrollLeft || x + card * zoom > el.scrollLeft + el.clientWidth)
      el.scrollLeft = x + (card * zoom - el.clientWidth) / 2;
    if (
      y - 27 * zoom < el.scrollTop ||
      y + 27 * zoom > el.scrollTop + el.clientHeight
    )
      el.scrollTop = y - el.clientHeight / 2;
  }, [active, zoom]);

  return (
    <>
      <div
        className={styles.viewport}
        ref={viewport}
        onPointerDown={(event) => {
          if (
            event.pointerType !== 'mouse' ||
            event.button !== 0 ||
            (event.target instanceof Element && event.target.closest('button'))
          )
            return;
          const el = event.currentTarget;
          const rect = el.getBoundingClientRect();
          if (
            event.clientX >= rect.left + el.clientWidth ||
            event.clientY >= rect.top + el.clientHeight
          )
            return;
          el.setPointerCapture(event.pointerId);
          drag.current = {
            x: event.clientX + el.scrollLeft,
            y: event.clientY + el.scrollTop,
          };
        }}
        onPointerMove={(event) => {
          if (!drag.current) return;
          const el = event.currentTarget;
          el.scrollLeft = drag.current.x - event.clientX;
          el.scrollTop = drag.current.y - event.clientY;
        }}
        onLostPointerCapture={() => {
          drag.current = undefined;
        }}
      >
        <div
          style={{ width: width * zoom, height: height * zoom, margin: 'auto' }}
        >
          <div
            className={styles.drawing}
            style={{ width, height, transform: `scale(${zoom})` }}
          >
            {hosts.map((host, index) => (
              <div
                key={host.Id}
                className={styles.lane}
                style={{ left: index * (lane + gap), width: lane }}
              >
                <div className={styles.title}>
                  <Server size={17} />
                  <strong>{host.Name}</strong>
                  <span>
                    #{host.Id} · {host.Type === 2 ? 'Agent' : 'Docker'}
                  </span>
                </div>
              </div>
            ))}
            <svg width={width} height={height} aria-hidden="true">
              <defs>
                <marker
                  id="map-arrow"
                  viewBox="0 0 10 10"
                  refX="9"
                  refY="5"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto-start-reverse"
                >
                  <path d="M 0 0 L 10 5 L 0 10 z" fill="context-stroke" />
                </marker>
              </defs>
              {edges.map((edge, i) => {
                const { from, to, kind, detail } = edge;
                const a = positions.get(from);
                const b = positions.get(to);
                if (!a || !b) return null;
                const dim = selected && selected !== from && selected !== to;
                return (
                  <path
                    key={`${from.key}:${to.key}:${kind}:${detail}`}
                    d={path(a, b, i)}
                    className={styles[kind]}
                    fill="none"
                    strokeWidth={selected && !dim ? 3 : 2}
                    opacity={dim ? 0.26 : 1}
                    markerEnd={
                      kind === 'membership' || kind === 'overlay'
                        ? undefined
                        : 'url(#map-arrow)'
                    }
                  >
                    <title>{`${from.name} → ${to.name} · ${kinds[kind]} ${detail}`}</title>
                  </path>
                );
              })}
            </svg>
            {ordered.map((node) => {
              const pos = positions.get(node);
              if (!pos) return null;
              const isNetwork = node.kind === 'network';
              return (
                <button
                  type="button"
                  key={node.key}
                  className={styles.node}
                  style={{ left: pos.x, top: pos.y - 27, width: card }}
                  aria-pressed={selected === node}
                  aria-label={`${node.host.Name} ${node.kind} ${node.name}`}
                  title={`${node.name} · ${node.summary}`}
                  data-dimmed={
                    !!selected && selected !== node && !related.has(node)
                  }
                  onClick={() => onSelect(node)}
                >
                  {isNetwork ? (
                    <Network size={18} className={styles.netIcon} />
                  ) : (
                    <Box
                      size={18}
                      className={node.running ? styles.running : styles.stopped}
                    />
                  )}
                  <span>
                    <strong>{node.name}</strong>
                    <small>{node.summary}</small>
                  </span>
                </button>
              );
            })}
          </div>
        </div>
      </div>
      <div className={styles.zoom}>
        <button
          type="button"
          aria-label="Zoom out"
          disabled={zoom <= 0.2}
          onClick={() => setScale(Math.max(0.2, zoom - 0.1))}
        >
          <Minus size={15} />
        </button>
        <button
          type="button"
          onClick={() => setScale(1)}
          aria-label="Reset zoom"
        >
          {Math.round(zoom * 100)}%
        </button>
        <button
          type="button"
          aria-label="Zoom in"
          disabled={zoom >= 1.5}
          onClick={() => setScale(Math.min(1.5, zoom + 0.1))}
        >
          <Plus size={15} />
        </button>
        <button type="button" onClick={() => setScale('fit')}>
          <Maximize size={14} /> Fit
        </button>
      </div>
    </>
  );
}
