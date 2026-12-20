import ELK, { ElkNode } from 'elkjs/lib/elk-api';

export type Point = { x: number; y: number };
export type Box = Point & { width: number; height: number };
export type LayoutInput = {
  nodes: { key: string; host: string; group?: string }[];
  edges: { key: string; from: string; to: string }[];
  pins: Record<string, Point>;
  direction: 'RIGHT' | 'DOWN';
};
export type Layout = {
  nodes: Record<string, Box>;
  groups: Record<string, Box>;
  edges: Record<string, string>;
  // Retain the original geometry for collision checks when a card is pinned.
  routes?: Record<string, Point[][]>;
  width: number;
  height: number;
};

const card = { width: 202, height: 80 };
const gap = 36;
const pad = 20;
const header = 54;

// Use the same tree for both layouts. Only IDs, sizes and relations enter ELK.
function hierarchy({ nodes, edges, direction }: LayoutInput): ElkNode {
  const root: ElkNode = {
    id: 'root',
    children: [],
    layoutOptions: {
      'elk.algorithm': 'layered',
      'elk.hierarchyHandling': 'INCLUDE_CHILDREN',
      'elk.edgeRouting': 'ORTHOGONAL',
      'elk.direction': direction,
      'elk.spacing.componentComponent': String(gap),
      'elk.spacing.nodeNode': String(gap),
      'elk.layered.spacing.nodeNodeBetweenLayers': '68',
      'elk.padding': '[top=24,left=24,bottom=24,right=24]',
    },
    edges: edges.map(({ key, from, to }) => ({
      id: key,
      sources: [from],
      targets: [to],
    })),
  };
  const groups = new Map<string, ElkNode>();
  function group(parent: ElkNode, id: string) {
    const found = groups.get(id);
    if (found) return found;
    const node: ElkNode = {
      id,
      children: [],
      layoutOptions: {
        'elk.padding': `[top=${header},left=${pad},bottom=${pad},right=${pad}]`,
      },
    };
    groups.set(id, node);
    parent.children?.push(node);
    return node;
  }
  nodes.forEach(({ key, host, group: stack }) => {
    const env = group(root, host);
    const parent = stack ? group(env, stack) : env;
    parent.children?.push({ id: key, ...card });
  });
  return root;
}

// A deterministic grid for the first paint and browsers where workers fail.
// Pack children bottom up so an entire stack occupies one grid cell.
function pack(node: ElkNode, direction: LayoutInput['direction']): ElkNode {
  if (!node.children?.length) return node;
  const vertical = direction === 'DOWN';
  const children: ElkNode[] = [];
  const perLine = Math.ceil(Math.sqrt(node.children.length));
  let x = pad;
  let y = node.id === 'root' ? pad : header;
  let right = x;
  let bottom = y;
  node.children.forEach((n, i) => {
    const child = pack(n, direction);
    if (i && i % perLine === 0) {
      x = vertical ? right + gap : pad;
      y = vertical ? (node.id === 'root' ? pad : header) : bottom + gap;
    }
    children.push({ ...child, x, y });
    const w = child.width || 0;
    const h = child.height || 0;
    right = Math.max(right, x + w);
    bottom = Math.max(bottom, y + h);
    if (vertical) y += h + gap;
    else x += w + gap;
  });
  return { ...node, children, width: right + pad, height: bottom + pad };
}

function path(points: Point[]) {
  return points.map(({ x, y }, i) => `${i ? 'L' : 'M'}${x},${y}`).join(' ');
}

function translate(point: Point, offset: Point) {
  return { x: point.x + offset.x, y: point.y + offset.y };
}

// ELK edge sections are relative to the lowest common ancestor of the
// endpoints, even though all edges are stored at the root of the input.
function flatten(input: LayoutInput, root: ElkNode): Layout {
  const nodes: Layout['nodes'] = Object.create(null);
  const groups: Layout['groups'] = Object.create(null);
  const routes: Record<string, Point[][]> = Object.create(null);
  function visit(node: ElkNode, parent: Point) {
    node.children?.forEach((child) => {
      const box = {
        x: parent.x + (child.x || 0),
        y: parent.y + (child.y || 0),
        width: child.width || 0,
        height: child.height || 0,
      };
      if (child.children?.length) {
        groups[child.id] = box;
        visit(child, box);
      } else {
        nodes[child.id] = box;
      }
    });
  }
  const origin = { x: 0, y: 0 };
  visit(root, origin);
  root.edges?.forEach(({ id, container, sections }) => {
    const offset = (container && groups[container]) || origin;
    if (sections?.length) {
      routes[id] = sections.map(({ startPoint, endPoint, bendPoints }) =>
        [startPoint, ...(bendPoints || []), endPoint].map((p) =>
          translate(p, offset)
        )
      );
    }
  });
  return routeMissing(input, {
    nodes,
    groups,
    edges: {},
    routes,
    width: root.width || 0,
    height: root.height || 0,
  });
}

function bounds(children: Box[]): Box {
  const x = Math.min(...children.map((box) => box.x)) - pad;
  const y = Math.min(...children.map((box) => box.y)) - header;
  return {
    x,
    y,
    width: Math.max(...children.map((box) => box.x + box.width)) + pad - x,
    height: Math.max(...children.map((box) => box.y + box.height)) + pad - y,
  };
}

function crosses(box: Box, a: Point, b: Point) {
  return (
    Math.max(a.x, b.x) > box.x &&
    Math.min(a.x, b.x) < box.x + box.width &&
    Math.max(a.y, b.y) > box.y &&
    Math.min(a.y, b.y) < box.y + box.height
  );
}

// Try direct elbows first. For stacked rows, prefer the free channels beside
// the cards. The outer margins provide a final lane around the diagram.
function route(
  a: Box,
  b: Box,
  obstacles: Box[],
  height: number,
  index: number
) {
  const ax = a.x + a.width / 2;
  const ay = a.y + a.height / 2;
  const bx = b.x + b.width / 2;
  const by = b.y + b.height / 2;
  const shift = (index % 5) * 2 - 4;
  if (a === b) {
    const x = a.x + a.width;
    return [
      { x, y: ay - 14 },
      { x: x + 12 + shift, y: ay - 14 },
      { x: x + 12 + shift, y: ay + 14 },
      { x, y: ay + 14 },
    ];
  }
  const options: Point[][] = [];
  if (Math.abs(ax - bx) > a.width + 12) {
    const x = (ax + bx) / 2 + shift;
    options.push([
      { x: ax < bx ? a.x + a.width : a.x, y: ay },
      { x, y: ay },
      { x, y: by },
      { x: ax < bx ? b.x : b.x + b.width, y: by },
    ]);
  }
  if (Math.abs(ay - by) > a.height + 12) {
    const y = (ay + by) / 2 + shift;
    options.push([
      { x: ax, y: ay < by ? a.y + a.height : a.y },
      { x: ax, y },
      { x: bx, y },
      { x: bx, y: ay < by ? b.y : b.y + b.height },
    ]);
  }
  for (const side of [-1, 1]) {
    const start = { x: ax + (side * a.width) / 2, y: ay };
    const end = { x: bx + (side * b.width) / 2, y: by };
    const x = start.x + side * (12 + shift);
    const x2 = end.x + side * (12 + shift);
    options.push([start, { x, y: ay }, { x, y: by }, end]);
    for (const y of [10 + shift, height - 10 + shift]) {
      options.push([
        start,
        { x, y: ay },
        { x, y },
        { x: x2, y },
        { x: x2, y: by },
        end,
      ]);
    }
  }
  return options.find((points) => !blocked(points, obstacles)) || options[0];
}

function blocked(points: Point[], boxes: Box[]) {
  return boxes.some((box) =>
    points.some((p, i) => i > 0 && crosses(box, points[i - 1], p))
  );
}

function routeMissing(input: LayoutInput, layout: Layout): Layout {
  const edges: Layout['edges'] = Object.create(null);
  const routes = { ...layout.routes };
  const boxes = Object.values(layout.nodes);
  input.edges.forEach(({ key, from, to }, i) => {
    const a = layout.nodes[from];
    const b = layout.nodes[to];
    if (a && b) {
      routes[key] ??= [route(a, b, boxes, layout.height, i)];
      edges[key] = routes[key].map(path).join(' ');
    }
  });
  return { ...layout, edges, routes };
}

// Find the closest free slot on the same row or column. Check only card
// boundaries, so placement is bounded by the visible card count.
function placePin(pin: Point, group: boolean, occupied: Box[]): Box {
  const left = (group ? 3 : 2) * pad;
  const top = (group ? 2 : 1) * header + pad;
  const x = Math.max(pin.x, left);
  const y = Math.max(pin.y, top);
  const clearance = 12;
  function free(p: Point) {
    return (
      p.x >= left &&
      p.y >= top &&
      !occupied.some(
        (b) =>
          p.x < b.x + b.width + clearance &&
          p.x + card.width + clearance > b.x &&
          p.y < b.y + b.height + clearance &&
          p.y + card.height + clearance > b.y
      )
    );
  }
  if (free({ x, y })) return { x, y, ...card };
  const candidates = occupied.flatMap((b) => [
    { x, y: b.y + b.height + clearance },
    { x, y: b.y - card.height - clearance },
    { x: b.x + b.width + clearance, y },
    { x: b.x - card.width - clearance, y },
  ]);
  function distance(p: Point) {
    return Math.abs(p.x - x) + Math.abs(p.y - y);
  }
  candidates.sort((a, b) => distance(a) - distance(b));
  return { ...(candidates.find(free) || { x, y }), ...card };
}

// Keep the automatic placement immutable so a pin can be undone immediately.
export function applyPins(input: LayoutInput, layout: Layout): Layout {
  if (!Object.keys(input.pins).length) return layout;
  const nodes = { ...layout.nodes };
  const groups = { ...layout.groups };
  const children = new Map<string, Box[]>();
  const stacks = new Map<string, string>();
  const hosts = new Set<string>();
  function include(parent: string, child: Box) {
    const list = children.get(parent) || [];
    list.push(child);
    children.set(parent, list);
  }
  const moved = new Set<string>();
  const changedGroups = new Set<string>();
  const occupied: Box[] = [];
  const pending = new Map<string, Point>();
  input.nodes.forEach(({ key }) => {
    const pin = input.pins[key];
    if (!nodes[key]) return;
    if (pin && Number.isFinite(pin.x) && Number.isFinite(pin.y))
      pending.set(key, pin);
    else occupied.push(nodes[key]);
  });
  input.nodes.forEach(({ key, group, host }) => {
    const pin = pending.get(key);
    const node = layout.nodes[key];
    if (!node) return;
    if (pin) {
      const position = placePin(pin, !!group, occupied);
      occupied.push(position);
      if (position.x !== node.x || position.y !== node.y) {
        nodes[key] = position;
        moved.add(key);
        changedGroups.add(host);
        if (group) changedGroups.add(group);
      }
    }
    hosts.add(host);
    if (group) stacks.set(group, host);
    include(group || host, nodes[key]);
  });
  if (!moved.size) return layout;
  stacks.forEach((host, stack) => {
    if (changedGroups.has(stack))
      groups[stack] = bounds(children.get(stack) || []);
    include(host, groups[stack]);
  });
  hosts.forEach((host) => {
    if (changedGroups.has(host))
      groups[host] = bounds(children.get(host) || []);
  });
  const frames = Object.values(groups);
  const width = Math.max(
    layout.width,
    ...frames.map((g) => g.x + g.width + pad)
  );
  const height = Math.max(
    layout.height,
    ...frames.map((g) => g.y + g.height + pad)
  );

  // A pin must not disturb a remote stack's ELK paths. Only redraw incident
  // links and links where the dragged card now sits on top of a segment.
  const routes = { ...layout.routes };
  const obstacles = Array.from(moved, (key) => nodes[key]);
  input.edges.forEach(({ key, from, to }) => {
    if (
      moved.has(from) ||
      moved.has(to) ||
      routes[key]?.some((points) => blocked(points, obstacles))
    ) {
      delete routes[key];
    }
  });
  return routeMissing(input, {
    nodes,
    groups,
    edges: {},
    routes,
    width,
    height,
  });
}

export function fallbackLayout(input: LayoutInput): Layout {
  const layout = flatten(input, pack(hierarchy(input), input.direction));
  return applyPins(input, layout);
}

export async function autoLayout(
  input: LayoutInput,
  signal: AbortSignal
): Promise<Layout> {
  if (signal.aborted) throw new DOMException('Layout cancelled', 'AbortError');
  if (!input.nodes.length) return fallbackLayout(input);
  // Only the small ELK API is in the main bundle. Webpack copies the worker
  // under a versioned filename so upgrades also work with cached assets.
  const worker = new Worker(
    new URL('elk-worker-0.12.2.min.js', document.baseURI)
  );
  let timeout: number | undefined;
  let abort: (() => void) | undefined;
  try {
    const failed = new Promise<never>((_resolve, reject) => {
      abort = () => reject(new DOMException('Layout cancelled', 'AbortError'));
      signal.addEventListener('abort', abort, { once: true });
      worker.onerror = (event) => {
        event.preventDefault();
        reject(new Error('Layout worker unavailable'));
      };
      timeout = window.setTimeout(
        () => reject(new Error('Layout timed out')),
        8000
      );
    });
    const elk = new ELK({
      workerFactory: () => worker,
      algorithms: ['layered'],
    });
    const result = await Promise.race([elk.layout(hierarchy(input)), failed]);
    return applyPins(input, flatten(input, result));
  } finally {
    worker.terminate();
    if (abort) signal.removeEventListener('abort', abort);
    window.clearTimeout(timeout);
  }
}
