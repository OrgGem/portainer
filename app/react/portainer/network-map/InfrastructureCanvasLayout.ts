import type { Cable, DiagramBody, DiagramNode, Point } from './diagram';
import type { Box } from './topologyLayout';

export const portColumns = 6;
const tier = {
  site: 0,
  rack: 0,
  external: 0,
  router: 0,
  vpn: 0,
  switch: 1,
  server: 2,
  host: 2,
  network: 3,
  container: 3,
};

export function cardSize(node: DiagramNode) {
  const count = node.device?.ports.length || 0;
  return {
    width: Math.max(236, Math.min(count, portColumns) * 72 + 20),
    height: 84 + Math.ceil(count / portColumns) * 42,
  };
}

function overlaps(a: Box, b: Box) {
  return (
    a.x < b.x + b.width &&
    a.y < b.y + b.height &&
    a.x + a.width > b.x &&
    a.y + a.height > b.y
  );
}

// Never walk the cable graph recursively. Rings and redundant uplinks are valid.
// Put peers in port order where possible, keeping site and rack members together.
export function infrastructurePositions(
  nodes: DiagramNode[],
  links: Cable[],
  positions: DiagramBody['positions']
) {
  const ports = new Map<string, number>();
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  function order(source: string, port: string, target: string) {
    const node = byKey.get(source);
    const peer = byKey.get(target);
    if (!node?.device || !peer || tier[node.kind] >= tier[peer.kind]) return;
    const index = node.device.ports.findIndex((p) => p.name === port);
    if (index >= 0) ports.set(target, index);
  }
  links.forEach((l) => {
    order(l.from, l.fromPort, l.to);
    order(l.to, l.toPort, l.from);
  });

  const rows: DiagramNode[][] = [];
  const perRow = Math.max(4, Math.ceil(Math.sqrt(nodes.length)));
  for (const level of [0, 1, 2, 3]) {
    const members = nodes.filter((n) => tier[n.kind] === level);
    members.sort(
      (a, b) =>
        (a.device?.parentId || '').localeCompare(b.device?.parentId || '') ||
        (ports.get(a.key) ?? 100) - (ports.get(b.key) ?? 100)
    );
    for (let i = 0; i < members.length; i += perRow)
      rows.push(members.slice(i, i + perRow));
  }
  const widths = rows.map((row) =>
    row.reduce((width, n) => width + cardSize(n).width + 64, 0)
  );
  const widest = Math.max(0, ...widths);
  const result: DiagramBody['positions'] = {};
  const pinned = nodes.flatMap((node) => {
    const pin = positions[node.key];
    return pin ? [{ ...pin, ...cardSize(node) }] : [];
  });
  pinned.sort((a, b) => a.x - b.x);
  let y = 50;
  rows.forEach((row, index) => {
    let x = 36 + Math.round((widest - widths[index]) / 2);
    row.forEach((node) => {
      const pin = positions[node.key];
      const size = cardSize(node);
      // Skip a free slot occupied by a pin after a device was added or removed.
      if (!pin) {
        for (const box of pinned) {
          if (overlaps({ x, y, ...size }, box)) x = box.x + box.width + 36;
        }
      }
      result[node.key] = pin || { x, y };
      x += size.width + 64;
    });
    y += Math.max(...row.map((n) => cardSize(n).height)) + 72;
  });
  return result;
}

export type Card = Box & { node: DiagramNode };

function anchor(card: Card, port: string, bottom: boolean) {
  const ports = card.node.device?.ports || [];
  const index = ports.findIndex((p) => p.name === port);
  const column = (index % portColumns) + 0.5;
  return {
    x:
      card.x +
      (index < 0
        ? card.width / 2
        : 10 +
          ((card.width - 20) * column) / Math.min(ports.length, portColumns)),
    y: card.y + (bottom ? card.height : 0),
  };
}

function path(a: Card, b: Card, cable: Cable, cards: Card[], index: number) {
  const down = a.y + a.height + 20 <= b.y;
  const up = b.y + b.height + 20 <= a.y;
  const start = anchor(a, cable.fromPort, down);
  const end = anchor(b, cable.toPort, up);
  const shift = ((index % 3) - 1) * 7;
  const y =
    up || down
      ? (start.y + end.y) / 2 + shift
      : Math.min(start.y, end.y) - 32 + shift;
  const candidates = [[start, { x: start.x, y }, { x: end.x, y }, end]];
  // Links that span more than one row can bypass intermediate cards.
  if (Math.abs(start.y - end.y) > 90 && (up || down)) {
    const dy = down ? 30 : -30;
    const y1 = start.y + dy + shift;
    const y2 = end.y - dy + shift;
    for (const x of [
      a.x - 24,
      a.x + a.width + 24,
      b.x - 24,
      b.x + b.width + 24,
      Math.min(...cards.map((c) => c.x)) - 24,
    ]) {
      candidates.push([
        start,
        { x: start.x, y: y1 },
        { x, y: y1 },
        { x, y: y2 },
        { x: end.x, y: y2 },
        end,
      ]);
    }
  }
  return (
    candidates.find(
      (points) =>
        !points.some((p, i) => {
          if (!i) return false;
          const prev = points[i - 1];
          const segment = {
            x: Math.min(p.x, prev.x),
            y: Math.min(p.y, prev.y),
            width: Math.abs(p.x - prev.x),
            height: Math.abs(p.y - prev.y),
          };
          return cards.some((r) => overlaps(r, segment));
        })
    ) || candidates[0]
  );
}

function labelBox(label: string, points: Point[], occupied: Box[]) {
  const width = label.length * 7.5 + 18;
  const height = 22;
  for (const [a, b] of [
    [points[1], points[2]],
    [points[0], points[1]],
    [points[points.length - 2], points[points.length - 1]],
  ]) {
    const box = {
      x: (a.x + b.x - width) / 2,
      y: (a.y + b.y - height) / 2,
      width,
      height,
    };
    if (!occupied.some((obstacle) => overlaps(obstacle, box))) {
      occupied.push(box);
      return box;
    }
  }
  return undefined;
}

export function cablePaths(cards: Card[], links: Cable[]) {
  const byKey = new Map(cards.map((c) => [c.node.key, c]));
  const occupied: Box[] = [...cards];
  return links.flatMap((link, index) => {
    const from = byKey.get(link.from);
    const to = byKey.get(link.to);
    if (!from || !to) return [];
    const points = path(from, to, link, cards, index);
    const title = link.label || (link.kind === 'vpn' ? 'VPN' : link.kind);
    const label = [
      title.length > 18 ? `${title.slice(0, 17)}…` : title,
      link.vlan && `VLAN ${link.vlan}`,
    ]
      .filter(Boolean)
      .join(' · ');
    return [
      { link, from, to, points, label, box: labelBox(label, points, occupied) },
    ];
  });
}
