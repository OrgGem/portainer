import { useEffect, useMemo, useRef, useState } from 'react';
import {
  Columns2,
  Maximize,
  Minus,
  Plus,
  RotateCcw,
  Rows2,
  Server,
} from 'lucide-react';

import { get, set } from '@/react/hooks/useLocalStorage';

import { Edge, Host, kinds, Resource } from './graph';
import { resourceTypes } from './resourceTypes';
import styles from './NetworkMap.module.css';

const cardW = 174;
const cardH = 54;
const margin = 42;
const hostGap = 86;
const headerTop = 100;
const horizontalHeader = 56;
const horizontalGutter = 44;

const minNodeGap = 8;
const maxNodeGap = 72;
const stepNodeGap = 2;
const defaultNodeGap = 18;

const minGroupGap = 42;
const maxGroupGap = 222;
const stepGroupGap = 6;
const defaultGroupGap = 66;

type Orientation = 'vertical' | 'horizontal';

type LayoutPrefs = {
  orientation: Orientation;
  nodeGap: number;
  groupGap: number;
};

type Position = {
  x: number;
  y: number;
  cx: number;
  cy: number;
  firstBand: boolean;
  lane: number;
};

type LaneBox = {
  host: Host;
  left: number;
  top: number;
  width: number;
  height: number;
};

function snapStep(val: number, min: number, max: number, step: number) {
  const clamped = Math.min(max, Math.max(min, val));
  return min + Math.round((clamped - min) / step) * step;
}

function layoutPrefsKey(userId?: number) {
  return `network-map.layout.${userId ?? 0}`;
}

function readLayoutPrefs(key: string): LayoutPrefs {
  try {
    const parsed = get<Partial<LayoutPrefs> | null>(key, null);
    if (!parsed || typeof parsed !== 'object') {
      return {
        orientation: 'vertical',
        nodeGap: defaultNodeGap,
        groupGap: defaultGroupGap,
      };
    }
    return {
      orientation:
        parsed.orientation === 'horizontal' ? 'horizontal' : 'vertical',
      nodeGap:
        typeof parsed.nodeGap === 'number' && Number.isFinite(parsed.nodeGap)
          ? snapStep(parsed.nodeGap, minNodeGap, maxNodeGap, stepNodeGap)
          : defaultNodeGap,
      groupGap:
        typeof parsed.groupGap === 'number' && Number.isFinite(parsed.groupGap)
          ? snapStep(parsed.groupGap, minGroupGap, maxGroupGap, stepGroupGap)
          : defaultGroupGap,
    };
  } catch {
    return {
      orientation: 'vertical',
      nodeGap: defaultNodeGap,
      groupGap: defaultGroupGap,
    };
  }
}

function layoutVertical(nodes: Resource[], nodeGap: number, groupGap: number) {
  const hosts = Array.from(
    new Map(nodes.map((n) => [n.host.Id, n.host])).values()
  );
  const positions = new Map<Resource, Position>();
  const ordered: Resource[] = [];
  const laneW = 2 * cardW + groupGap + margin * 2;
  const stepY = cardH + nodeGap;
  let rows = 0;
  hosts.forEach((host, index) => {
    const members = nodes.filter((n) => n.host.Id === host.Id);
    const networks = members.filter((n) => n.kind !== 'container');
    const containers = members.filter((n) => n.kind === 'container');
    const count = Math.max(networks.length, containers.length, 1);
    rows = Math.max(rows, count);
    const columns =
      index % 2 === 0 ? [networks, containers] : [containers, networks];
    columns.forEach((column, colIdx) => {
      const left = colIdx === 0;
      column
        .sort((a, b) => a.name.localeCompare(b.name))
        .forEach((node, i) => {
          ordered.push(node);
          const x =
            index * (laneW + hostGap) + margin + (left ? 0 : cardW + groupGap);
          const cy = headerTop + stepY * (((i + 0.5) * count) / column.length);
          positions.set(node, {
            x,
            y: cy - cardH / 2,
            cx: x + cardW / 2,
            cy,
            firstBand: left,
            lane: index,
          });
        });
    });
  });
  const height = headerTop + rows * stepY + 14;
  const lanes: LaneBox[] = hosts.map((host, index) => ({
    host,
    left: index * (laneW + hostGap),
    top: 0,
    width: laneW,
    height,
  }));
  return {
    lanes,
    positions,
    ordered,
    width: Math.max(laneW, hosts.length * (laneW + hostGap) - hostGap),
    height,
  };
}

function layoutHorizontal(
  nodes: Resource[],
  nodeGap: number,
  groupGap: number
) {
  const hosts = Array.from(
    new Map(nodes.map((n) => [n.host.Id, n.host])).values()
  );
  const positions = new Map<Resource, Position>();
  const ordered: Resource[] = [];
  const stepX = cardW + nodeGap;
  const laneH = horizontalHeader + margin + cardH + groupGap + cardH + margin;
  const leftOffset = hosts.length > 1 ? horizontalGutter : 0;

  const perHost = hosts.map((host) => {
    const members = nodes.filter((n) => n.host.Id === host.Id);
    const networks = members
      .filter((n) => n.kind !== 'container')
      .sort((a, b) => a.name.localeCompare(b.name));
    const containers = members
      .filter((n) => n.kind === 'container')
      .sort((a, b) => a.name.localeCompare(b.name));
    return {
      host,
      networks,
      containers,
      count: Math.max(networks.length, containers.length, 1),
    };
  });

  const maxCols = Math.max(1, ...perHost.map((h) => h.count));
  const laneW = Math.max(460, margin * 2 + maxCols * stepX - nodeGap);
  const innerSpan = laneW - margin * 2 + nodeGap;

  perHost.forEach(({ networks, containers }, index) => {
    const laneTop = index * (laneH + hostGap);
    const bands =
      index % 2 === 0 ? [networks, containers] : [containers, networks];
    bands.forEach((band, bandIdx) => {
      const topRow = bandIdx === 0;
      const y =
        laneTop + horizontalHeader + margin + (topRow ? 0 : cardH + groupGap);
      band.forEach((node, i) => {
        ordered.push(node);
        const cx =
          leftOffset +
          margin -
          nodeGap / 2 +
          ((i + 0.5) * innerSpan) / band.length;
        positions.set(node, {
          x: cx - cardW / 2,
          y,
          cx,
          cy: y + cardH / 2,
          firstBand: topRow,
          lane: index,
        });
      });
    });
  });

  const height = Math.max(laneH, hosts.length * (laneH + hostGap) - hostGap);
  const lanes: LaneBox[] = hosts.map((host, index) => ({
    host,
    left: leftOffset,
    top: index * (laneH + hostGap),
    width: laneW,
    height: laneH,
  }));
  return {
    lanes,
    positions,
    ordered,
    width: leftOffset + laneW,
    height,
  };
}

// Route dependencies in the outer margin and distant links strictly inside gaps/gutters.
function pathVertical(
  a: Position,
  b: Position,
  index: number,
  groupGap: number
) {
  const offset = (index % 5) * 4;
  if (a.lane === b.lane && a.firstBand === b.firstBand) {
    const x = a.x + (a.firstBand ? 0 : cardW);
    const bend = x + (a.firstBand ? -1 : 1) * (20 + offset);
    return `M ${x} ${a.cy} C ${bend} ${a.cy}, ${bend} ${b.cy}, ${x} ${b.cy}`;
  }
  const facing =
    a.x > b.x ? a.firstBand && !b.firstBand : !a.firstBand && b.firstBand;
  if (a.lane === b.lane || (Math.abs(a.lane - b.lane) === 1 && facing)) {
    const x = a.x + (a.x < b.x ? cardW : 0);
    const end = b.x + (a.x < b.x ? 0 : cardW);
    const mid = (x + end) / 2;
    return `M ${x} ${a.cy} C ${mid} ${a.cy}, ${mid} ${b.cy}, ${end} ${b.cy}`;
  }
  const x = a.x + (a.firstBand ? cardW : 0);
  const end = b.x + (b.firstBand ? cardW : 0);
  const turn = Math.min(18 + offset, Math.max(8, groupGap - 8));
  const startTurn = x + (a.firstBand ? turn : -turn);
  const endTurn = end + (b.firstBand ? turn : -turn);
  const y = 72 + offset;
  return `M ${x} ${a.cy} H ${startTurn} V ${y} H ${endTurn} V ${b.cy} H ${end}`;
}

function pathHorizontal(
  a: Position,
  b: Position,
  index: number,
  groupGap: number
) {
  const offset = (index % 5) * 4;
  if (a.lane === b.lane && a.firstBand === b.firstBand) {
    const y = a.y + (a.firstBand ? 0 : cardH);
    const bend = y + (a.firstBand ? -1 : 1) * (14 + offset);
    return `M ${a.cx} ${y} C ${a.cx} ${bend}, ${b.cx} ${bend}, ${b.cx} ${y}`;
  }
  if (a.lane === b.lane) {
    const y = a.y + (a.y < b.y ? cardH : 0);
    const end = b.y + (a.y < b.y ? 0 : cardH);
    const mid = (y + end) / 2;
    return `M ${a.cx} ${y} C ${a.cx} ${mid}, ${b.cx} ${mid}, ${b.cx} ${end}`;
  }
  // Cross-lane horizontal links route through the dedicated left gutter outside
  // lane boxes, using top/bottom lane margins so paths never cross lane titles or cards.
  const startY = a.y + (a.firstBand ? 0 : cardH);
  const endY = b.y + (b.firstBand ? 0 : cardH);
  const turn = Math.min(
    12 + offset,
    Math.max(8, Math.min(margin, groupGap) - 8)
  );
  const startTurn = startY + (a.firstBand ? -turn : turn);
  const endTurn = endY + (b.firstBand ? -turn : turn);
  const x = 12 + offset;
  return `M ${a.cx} ${startY} V ${startTurn} H ${x} V ${endTurn} H ${b.cx} V ${endY}`;
}

export type GraphProps = {
  nodes: Resource[];
  edges: Edge[];
  selected?: Resource;
  userId?: number;
  onSelect: (node: Resource) => void;
};

export function MapCanvas({
  nodes,
  edges,
  selected,
  userId,
  onSelect,
}: GraphProps) {
  const storageKey = layoutPrefsKey(userId);
  const [prefsState, setPrefsState] = useState<{
    key: string;
    prefs: LayoutPrefs;
  }>(() => ({
    key: storageKey,
    prefs: readLayoutPrefs(storageKey),
  }));
  const prefs =
    prefsState.key === storageKey
      ? prefsState.prefs
      : readLayoutPrefs(storageKey);
  const { orientation, nodeGap, groupGap } = prefs;

  const didMount = useRef(false);
  useEffect(() => {
    if (!didMount.current) {
      didMount.current = true;
      return;
    }
    try {
      set(storageKey, prefs);
    } catch {
      // Ignore storage errors in restricted contexts.
    }
  }, [storageKey, prefs]);

  function updatePrefs(patch: Partial<LayoutPrefs>) {
    setPrefsState((prev) => {
      const base =
        prev.key === storageKey ? prev.prefs : readLayoutPrefs(storageKey);
      return { key: storageKey, prefs: { ...base, ...patch } };
    });
  }

  const { lanes, positions, ordered, width, height } = useMemo(
    () =>
      orientation === 'horizontal'
        ? layoutHorizontal(nodes, nodeGap, groupGap)
        : layoutVertical(nodes, nodeGap, groupGap),
    [nodes, orientation, nodeGap, groupGap]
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
  const [vpSize, setVpSize] = useState<{ width: number; height: number }>();
  const viewport = useRef<HTMLDivElement>(null);
  const drag = useRef<{ x: number; y: number }>();

  useEffect(() => {
    const el = viewport.current;
    if (!el || typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(([entry]) => {
      const box = entry.contentRect;
      if (box.width && box.height) {
        setVpSize({ width: box.width, height: box.height });
      }
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const fit = useMemo(() => {
    if (!vpSize) return 1;
    return Math.max(
      0.2,
      Math.min(1, vpSize.width / width, vpSize.height / height)
    );
  }, [vpSize, width, height]);

  const zoom =
    typeof scale === 'number'
      ? scale
      : Math.max(fit, scale === 'auto' ? 0.7 : 0.2);

  const active = selected && positions.get(selected);
  const selectedKey = selected?.key;
  const lastScrolledRef = useRef('');
  useEffect(() => {
    const token = selectedKey ? `${selectedKey}|${orientation}` : '';
    if (!token) {
      lastScrolledRef.current = '';
      return;
    }
    if (lastScrolledRef.current === token) return;
    const el = viewport.current;
    if (!el || !active) return;
    lastScrolledRef.current = token;
    const x = active.x * zoom + 16;
    const y = active.cy * zoom + 16;
    if (x < el.scrollLeft || x + cardW * zoom > el.scrollLeft + el.clientWidth)
      el.scrollLeft = x + (cardW * zoom - el.clientWidth) / 2;
    if (
      y - (cardH / 2) * zoom < el.scrollTop ||
      y + (cardH / 2) * zoom > el.scrollTop + el.clientHeight
    )
      el.scrollTop = y - el.clientHeight / 2;
  }, [active, zoom, selectedKey, orientation]);

  const edgePath = orientation === 'horizontal' ? pathHorizontal : pathVertical;
  const isDefaultSpacing =
    nodeGap === defaultNodeGap && groupGap === defaultGroupGap;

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
            {lanes.map((box) => (
              <div
                key={box.host.Id}
                className={styles.lane}
                style={{
                  left: box.left,
                  top: box.top,
                  width: box.width,
                  height: box.height,
                }}
              >
                <div className={styles.title}>
                  <Server size={17} />
                  <strong>{box.host.Name}</strong>
                  <span>
                    #{box.host.Id} · {box.host.Type === 2 ? 'Agent' : 'Docker'}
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
                    d={edgePath(a, b, i, groupGap)}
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
              const { Icon } = resourceTypes[node.kind];
              return (
                <button
                  type="button"
                  key={node.key}
                  className={styles.node}
                  style={{ left: pos.x, top: pos.y, width: cardW }}
                  aria-pressed={selected === node}
                  aria-label={`${node.host.Name} ${node.kind} ${node.name}`}
                  title={`${node.name} · ${node.summary}`}
                  data-dimmed={
                    !!selected && selected !== node && !related.has(node)
                  }
                  onClick={() => onSelect(node)}
                >
                  <Icon
                    size={18}
                    className={
                      node.kind !== 'container'
                        ? styles.netIcon
                        : node.running
                          ? styles.running
                          : styles.stopped
                    }
                  />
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
        <div
          className={styles.orientationSwitch}
          role="group"
          aria-label="Map orientation"
        >
          <button
            type="button"
            aria-pressed={orientation === 'vertical'}
            onClick={() => updatePrefs({ orientation: 'vertical' })}
          >
            <Columns2 size={14} /> Vertical
          </button>
          <button
            type="button"
            aria-pressed={orientation === 'horizontal'}
            onClick={() => updatePrefs({ orientation: 'horizontal' })}
          >
            <Rows2 size={14} /> Horizontal
          </button>
        </div>
        <div className={styles.spacingGroup}>
          <label className={styles.slider}>
            <span>Item gap</span>
            <input
              type="range"
              aria-label="Item gap"
              min={minNodeGap}
              max={maxNodeGap}
              step={stepNodeGap}
              value={nodeGap}
              onChange={(e) => updatePrefs({ nodeGap: Number(e.target.value) })}
            />
            <small>{nodeGap}px</small>
          </label>
          <label className={styles.slider}>
            <span>Group gap</span>
            <input
              type="range"
              aria-label="Group gap"
              min={minGroupGap}
              max={maxGroupGap}
              step={stepGroupGap}
              value={groupGap}
              onChange={(e) =>
                updatePrefs({ groupGap: Number(e.target.value) })
              }
            />
            <small>{groupGap}px</small>
          </label>
          {!isDefaultSpacing && (
            <button
              type="button"
              aria-label="Reset spacing"
              onClick={() =>
                updatePrefs({
                  nodeGap: defaultNodeGap,
                  groupGap: defaultGroupGap,
                })
              }
            >
              <RotateCcw size={13} /> Reset
            </button>
          )}
        </div>
        <div className={styles.zoomControls}>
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
      </div>
    </>
  );
}
