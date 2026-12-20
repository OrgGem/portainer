import {
  PointerEvent as ReactPointerEvent,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  Box,
  Building2,
  Cloud,
  Layers,
  Maximize,
  Minus,
  Network,
  Plus,
  Router,
  Server,
  ShieldCheck,
  Workflow,
} from 'lucide-react';

import type {
  Cable,
  DiagramBody,
  DiagramNode,
  Point,
  Selection,
} from './diagram';
import {
  cablePaths,
  Card,
  cardSize,
  infrastructurePositions,
  portColumns,
} from './InfrastructureCanvasLayout';
import styles from './InfrastructureCanvas.module.css';

export { infrastructurePositions };

type Props = {
  nodes: DiagramNode[];
  links: Cable[];
  positions: DiagramBody['positions'];
  selection?: Selection;
  onSelect: (selection?: Selection) => void;
  onMove: (key: string, position: Point) => void;
  readOnly: boolean;
};

const icons = {
  site: Building2,
  rack: Layers,
  router: Router,
  switch: Network,
  external: Cloud,
  vpn: ShieldCheck,
  server: Server,
  container: Box,
  network: Workflow,
  host: Server,
};

type View = Point & { scale: number };
type Drag = {
  pointerId: number;
  key?: string;
  start: Point;
  origin: Point;
  view: View;
  moved: boolean;
};

function bounded({ x, y }: Point) {
  return {
    x: Math.max(0, Math.min(100000, Math.round(x))),
    y: Math.max(0, Math.min(100000, Math.round(y))),
  };
}

function newPosition(drag: Drag, e: ReactPointerEvent) {
  const scale = drag.key ? drag.view.scale : 1;
  return {
    x: drag.origin.x + (e.clientX - drag.start.x) / scale,
    y: drag.origin.y + (e.clientY - drag.start.y) / scale,
  };
}

function fit(cards: Card[], width: number, height: number) {
  if (!cards.length) return { x: 0, y: 0, scale: 1 };
  const left = Math.min(...cards.map((c) => c.x));
  const top = Math.min(...cards.map((c) => c.y));
  const right = Math.max(...cards.map((c) => c.x + c.width));
  const bottom = Math.max(...cards.map((c) => c.y + c.height));
  const scale = Math.min(
    1.15,
    width / (right - left + 106),
    (height - 40) / (bottom - top + 126)
  );
  return {
    x: (width - (left + right) * scale) / 2,
    y: (height - 20 - (top + bottom) * scale) / 2,
    scale,
  };
}

export function InfrastructureCanvas({
  nodes,
  links,
  positions,
  selection,
  onSelect,
  onMove,
  readOnly,
}: Props) {
  const viewport = useRef<HTMLDivElement>(null);
  const [size, resize] = useState({ width: 860, height: 560 });
  const [camera, setCamera] = useState<View>();
  const drag = useRef<Drag>();
  const dragged = useRef(false);
  const [moving, setMoving] = useState<{ key: string; position: Point }>();
  const layout = useMemo(
    () => infrastructurePositions(nodes, links, positions),
    [nodes, links, positions]
  );
  const cards = useMemo(
    () =>
      nodes.map((node) => ({
        node,
        ...cardSize(node),
        ...(moving?.key === node.key ? moving.position : layout[node.key]),
      })),
    [nodes, layout, moving]
  );
  const cables = useMemo(() => cablePaths(cards, links), [cards, links]);
  const view = camera || fit(cards, size.width, size.height);
  const byKey = new Map(nodes.map((node) => [node.key, node]));
  const connected = new Map<string, Set<string>>();
  const children = new Map<string, number>();
  nodes.forEach(({ device }) => {
    if (device?.parentId)
      children.set(device.parentId, (children.get(device.parentId) || 0) + 1);
  });
  function mark(key: string, port: string) {
    if (!port) return;
    if (!connected.has(key)) connected.set(key, new Set());
    connected.get(key)?.add(port);
  }
  links.forEach((l) => {
    mark(l.from, l.fromPort);
    mark(l.to, l.toPort);
  });

  useEffect(() => {
    if (!viewport.current || typeof ResizeObserver === 'undefined')
      return undefined;
    const observer = new ResizeObserver(([entry]) => {
      const { width, height } = entry.contentRect;
      if (width && height) resize({ width, height });
    });
    observer.observe(viewport.current);
    return () => observer.disconnect();
  }, []);

  function zoom(factor: number) {
    const scale = Math.max(0.01, Math.min(2.5, view.scale * factor));
    const ratio = scale / view.scale;
    setCamera({
      x: size.width / 2 + (view.x - size.width / 2) * ratio,
      y: size.height / 2 + (view.y - size.height / 2) * ratio,
      scale,
    });
  }

  function focus(point: Point) {
    const x = point.x * view.scale + view.x;
    const y = point.y * view.scale + view.y;
    if (
      x < 90 ||
      y < 40 ||
      x > size.width - 90 ||
      y > size.height - 85 ||
      view.scale < 0.6
    ) {
      const scale = Math.max(0.85, view.scale);
      setCamera({
        x: size.width / 2 - point.x * scale,
        y: (size.height - 40) / 2 - point.y * scale,
        scale,
      });
    }
  }

  function start(e: ReactPointerEvent<HTMLDivElement>) {
    if (!e.isPrimary || e.button !== 0) return;
    dragged.current = false;
    const target = (e.target as Element).closest('button,[role=button]');
    const key = target?.getAttribute('data-key') || undefined;
    if (target && (!key || readOnly)) return;
    drag.current = {
      pointerId: e.pointerId,
      key,
      view,
      start: { x: e.clientX, y: e.clientY },
      origin: key ? layout[key] : view,
      moved: false,
    };
    (target || e.currentTarget).setPointerCapture?.(e.pointerId);
  }

  function move(e: ReactPointerEvent<HTMLDivElement>) {
    const active = drag.current;
    if (!active || active.pointerId !== e.pointerId) return;
    if (
      !active.moved &&
      Math.hypot(e.clientX - active.start.x, e.clientY - active.start.y) < 5
    )
      return;
    active.moved = true;
    const position = newPosition(active, e);
    if (!active.key) setCamera({ ...active.view, ...position });
    else if (!readOnly) {
      setCamera(active.view);
      setMoving({ key: active.key, position: bounded(position) });
    }
  }

  function end(e: ReactPointerEvent<HTMLDivElement>) {
    const active = drag.current;
    if (!active || active.pointerId !== e.pointerId) return;
    drag.current = undefined;
    setMoving(undefined);
    dragged.current = active.moved;
    if (!active.key && !active.moved) onSelect();
    if (active.key && active.moved && !readOnly) {
      onMove(active.key, bounded(newPosition(active, e)));
    }
  }

  const selected =
    selection && 'node' in selection ? selection.node : undefined;
  const selectedCable =
    selection && 'cable' in selection ? selection.cable : undefined;
  const activeLink = links.find((l) => l.id === selectedCable);
  return (
    <div
      ref={viewport}
      className={styles.viewport}
      role="group"
      aria-label="Infrastructure diagram"
      onPointerDown={start}
      onPointerMove={move}
      onPointerUp={end}
      onPointerCancel={() => {
        drag.current = undefined;
        setMoving(undefined);
      }}
    >
      {nodes.length > 0 && (
        <div
          className={styles.drawing}
          style={{
            transform: `translate(${view.x}px,${view.y}px) scale(${view.scale})`,
          }}
        >
          {/* Portainer resets overflow on nested SVGs. Cables use world coordinates outside this origin. */}
          <svg
            width="1"
            height="1"
            className={styles.wiring}
            style={{ overflow: 'visible' }}
          >
            {cables.map(({ link, from, to, points, label, box }) => {
              const description = [
                link.kind === 'vpn' ? 'VPN' : link.kind,
                [from.node.name, link.fromPort].filter(Boolean).join(' / '),
                [to.node.name, link.toPort].filter(Boolean).join(' / '),
                link.label,
                link.vlan && `VLAN ${link.vlan}`,
              ]
                .filter(Boolean)
                .join(' · ');
              const path = points.map((p) => `${p.x},${p.y}`).join(' ');
              const picked = selectedCable === link.id;
              const related = selected === link.from || selected === link.to;
              function choose() {
                onSelect(picked ? undefined : { cable: link.id });
              }
              return (
                <g
                  key={link.id}
                  className={styles.link}
                  data-kind={link.kind}
                  data-muted={!!selection && !picked && !related}
                  data-selected={picked || related}
                  role="button"
                  tabIndex={0}
                  aria-label={`Cable · ${description}`}
                  aria-pressed={picked}
                  onClick={choose}
                  onFocus={(e) => {
                    if (e.currentTarget.matches(':focus-visible'))
                      focus(points[1]);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      choose();
                    }
                    if (e.key === 'Escape') onSelect();
                  }}
                >
                  <title>{description}</title>
                  <polyline
                    points={path}
                    fill="none"
                    stroke="transparent"
                    strokeWidth="16"
                  />
                  <polyline
                    points={path}
                    fill="none"
                    stroke="currentColor"
                    strokeLinejoin="round"
                    className={styles.line}
                  />
                  {[points[0], points[points.length - 1]].map((p, i) => (
                    <circle
                      key={i === 0 ? 'start' : 'end'}
                      cx={p.x}
                      cy={p.y}
                      r="4"
                      fill="currentColor"
                    />
                  ))}
                  {box && (
                    <>
                      <rect
                        x={box.x}
                        y={box.y}
                        width={box.width}
                        height={box.height}
                        rx="6"
                        stroke="currentColor"
                        fill="var(--paper)"
                      />
                      <text
                        x={box.x + box.width / 2}
                        y={box.y + 15}
                        textAnchor="middle"
                        fill="currentColor"
                      >
                        {label}
                      </text>
                    </>
                  )}
                </g>
              );
            })}
          </svg>
          {cards.map(({ node, x, y, width, height }) => {
            const Icon = icons[node.kind];
            const picked = node.key === selected;
            const adjacent =
              activeLink?.from === node.key || activeLink?.to === node.key;
            const source = node.stale
              ? 'Stale'
              : node.device
                ? 'Documented'
                : 'Docker';
            const ports = node.device?.ports || [];
            const parent =
              node.device && byKey.get(`device/${node.device.parentId}`);
            const site =
              parent?.device && byKey.get(`device/${parent.device.parentId}`);
            const path = [site?.name, parent?.name].filter(Boolean).join(' / ');
            const group = node.kind === 'site' || node.kind === 'rack';
            const count = children.get(node.device?.id || '') || 0;
            const caption = !node.device
              ? node.subtitle
              : group
                ? [path, `${count} member${count === 1 ? '' : 's'}`]
                    .filter(Boolean)
                    .join(' · ')
                : path ||
                  (ports.length
                    ? `${connected.get(node.key)?.size || 0} of ${ports.length} ports linked`
                    : 'No ports');
            return (
              <button
                key={node.key}
                type="button"
                className={styles.card}
                style={{ left: x, top: y, width, height }}
                data-key={node.key}
                data-source={source}
                data-movable={!readOnly}
                data-dragging={node.key === moving?.key}
                data-related={adjacent}
                aria-label={`${source} ${node.kind} ${node.name}`}
                aria-pressed={picked}
                title={`${node.name} · ${caption}`}
                onClick={(e) => {
                  if (!dragged.current || !e.detail)
                    onSelect(picked ? undefined : { node: node.key });
                }}
                onFocus={(e) => {
                  if (e.currentTarget.matches(':focus-visible'))
                    focus({ x: x + width / 2, y: y + height / 2 });
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Escape') onSelect();
                  if (!e.altKey || readOnly) return;
                  const steps: Record<string, Point> = {
                    ArrowLeft: { x: -16, y: 0 },
                    ArrowRight: { x: 16, y: 0 },
                    ArrowUp: { x: 0, y: -16 },
                    ArrowDown: { x: 0, y: 16 },
                  };
                  const step = steps[e.key];
                  if (step) {
                    e.preventDefault();
                    setCamera(view);
                    onMove(node.key, bounded({ x: x + step.x, y: y + step.y }));
                  }
                }}
              >
                <span className={styles.heading}>
                  <Icon size={16} />
                  {node.kind}
                  <span>{source}</span>
                </span>
                <strong>{node.name}</strong>
                <small>{caption}</small>
                {!!ports.length && (
                  <span
                    className={styles.ports}
                    style={{
                      gridTemplateColumns: `repeat(${Math.min(ports.length, portColumns)}, minmax(0,1fr))`,
                    }}
                  >
                    {ports.map((port) => (
                      <span
                        key={port.name}
                        data-connected={connected.get(node.key)?.has(port.name)}
                        data-highlight={
                          (activeLink?.from === node.key &&
                            activeLink.fromPort === port.name) ||
                          (activeLink?.to === node.key &&
                            activeLink.toPort === port.name)
                        }
                        title={`${port.name} · ${port.vlan ? `VLAN ${port.vlan}` : 'No VLAN'}`}
                      >
                        <b>{port.name}</b>
                        {port.vlan ? `VLAN ${port.vlan}` : 'No VLAN'}
                      </span>
                    ))}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      )}
      <div className={styles.tools}>
        <button type="button" aria-label="Zoom out" onClick={() => zoom(0.8)}>
          <Minus size={15} />
        </button>
        <span>{Math.round(view.scale * 100)}%</span>
        <button type="button" aria-label="Zoom in" onClick={() => zoom(1.25)}>
          <Plus size={15} />
        </button>
        <button type="button" onClick={() => setCamera(undefined)}>
          <Maximize size={14} />
          Fit
        </button>
      </div>
    </div>
  );
}
