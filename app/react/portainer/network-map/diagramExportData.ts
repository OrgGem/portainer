import { deviceKinds, DiagramBody, ExportGraph, Point } from './diagram';
import { maxDiagramBytes } from './diagramValidation';
import { fallbackLayout } from './topologyLayout';

export type ExportFormat = 'svg' | 'png' | 'csv' | 'md' | 'json';

const nodeKinds = new Set<string>([
  ...deviceKinds,
  'container',
  'host',
  'network',
  'stack',
  'service',
  'volume',
  'bind',
  'listener',
  'route',
  'collector',
  'destination',
]);
// Use the light canvas palette on the exported white background.
const edgeColors: Record<string, string> = {
  copper: '#087c70',
  fiber: '#8152b7',
  wireless: '#b4600e',
  vpn: '#316ec7',
  logical: '#526a85',
  membership: '#488ce0',
  dependency: '#9460da',
  declared: '#d77d19',
  manual: '#d84d8a',
  overlay: '#079883',
  namespace: '#0896a8',
  traffic: '#e15a47',
  storage: '#857044',
  logs: '#139d9a',
  link: '#64748b',
};

// A display name is opt-in. Accept only plain labels, even for the text
// formats. This excludes URLs, paths, IPs, markup and formula prefixes.
function displayName(value: string, fallback: string, named: boolean) {
  return named && /^[\p{L}\p{N}_][\p{L}\p{M}\p{N}_ -]{0,99}$/u.test(value)
    ? value
    : fallback;
}

function project(graph: ExportGraph, named: boolean) {
  const index = new Map<string, string>();
  const nodes = graph.nodes.map(({ key, kind, name, position }, i) => {
    const id = `N${i + 1}`;
    index.set(key, id);
    const type = nodeKinds.has(kind) ? kind : 'resource';
    const alias = `${type[0].toUpperCase()}${type.slice(1)} ${i + 1}`;
    return { id, kind: type, name: displayName(name, alias, named), position };
  });
  const edges = graph.edges.flatMap((edge) => {
    const from = index.get(edge.from);
    const to = index.get(edge.to);
    const kind = Object.hasOwn(edgeColors, edge.kind) ? edge.kind : 'link';
    return from && to ? [{ from, to, kind }] : [];
  });
  return { nodes, edges, index };
}

type Projection = ReturnType<typeof project>;

// The portable document contains only manual devices and the cables between
// them. Rebuild each record from scratch to exclude server and Docker fields.
function portable(body: DiagramBody, { nodes, edges, index }: Projection) {
  const devices = new Map<string, DiagramBody['devices'][number]>();
  const names = new Map(nodes.map((n) => [n.id, n.name]));
  const positions: Record<string, Point> = {};
  body.devices.forEach((device) => {
    const key = `device/${device.id}`;
    const id = index.get(key);
    if (!id) return;
    const pin = body.positions[key];
    if (pin) positions[`device/${id}`] = { x: pin.x, y: pin.y };
    devices.set(key, {
      id,
      kind: device.kind,
      name: names.get(id) || id,
      parentId: index.get(`device/${device.parentId}`) || '',
      note: '',
      ports: device.ports.map(({ vlan }, i) => ({
        name: `Port ${i + 1}`,
        vlan,
      })),
    });
  });
  const originals = new Map(
    body.devices.map((device) => [`device/${device.id}`, device])
  );
  function port(key: string, name: string) {
    const i = originals.get(key)?.ports.findIndex((p) => p.name === name) ?? -1;
    return devices.get(key)?.ports[i]?.name || '';
  }
  const links = body.links.flatMap((link, i) => {
    const from = devices.get(link.from);
    const to = devices.get(link.to);
    if (
      !from ||
      !to ||
      !edges.some(
        (edge) =>
          edge.from === from.id && edge.to === to.id && edge.kind === link.kind
      )
    )
      return [];
    return [
      {
        id: `C${i + 1}`,
        from: `device/${from.id}`,
        to: `device/${to.id}`,
        fromPort: port(link.from, link.fromPort),
        toPort: port(link.to, link.toPort),
        vlan: link.vlan,
        kind: link.kind,
        label: '',
      },
    ];
  });
  const document = {
    version: 1,
    name: 'Infrastructure',
    devices: [...devices.values()],
    links,
    positions,
  };
  const pretty = JSON.stringify(document, null, 2);
  const content =
    new TextEncoder().encode(pretty).byteLength > maxDiagramBytes
      ? JSON.stringify(document)
      : pretty;
  return {
    content,
    nodes: devices.size,
    edges: links.length,
  };
}

function inventory({ nodes, edges }: Projection, markdown: boolean) {
  const header = ['Record', 'Kind', 'ID', 'Name', 'From', 'To'];
  const rows = [
    ...nodes.map((n) => ['Node', n.kind, n.id, n.name, '', '']),
    ...edges.map((e) => ['Link', e.kind, '', '', e.from, e.to]),
  ];
  if (markdown)
    return [header, header.map(() => '---'), ...rows]
      .map((row) => `| ${row.join(' | ')} |`)
      .join('\n');
  return [header, ...rows]
    .map((row) =>
      row
        .map((value) => {
          const safe = /^[\s=+@-]/.test(value) ? `'${value}` : value;
          return `"${safe.replace(/"/g, '""')}"`;
        })
        .join(',')
    )
    .join('\r\n');
}

function schematic({ nodes, edges }: Projection) {
  const layout = fallbackLayout({
    nodes: nodes.map((n) => ({ key: n.id, host: 'map' })),
    direction: 'RIGHT',
    edges: edges.map(({ from, to }, i) => ({ key: `E${i}`, from, to })),
    pins: Object.fromEntries(
      nodes.flatMap((n) => (n.position ? [[n.id, n.position]] : []))
    ),
  });
  const width = Math.max(400, layout.width);
  const kinds = [...new Set(edges.map((e) => e.kind))];
  const columns = Math.floor((width - 48) / 135);
  const height = layout.height + Math.ceil(kinds.length / columns) * 24;
  const legend = kinds
    .map((kind, i) => {
      const x = 24 + (i % columns) * 135;
      const y = layout.height + Math.floor(i / columns) * 24;
      return `<g transform="translate(${x} ${y})">
      <rect width="22" height="4" rx="2" fill="${edgeColors[kind]}"/>
      <text x="29" y="6" font-size="13">${kind}</text>
    </g>`;
    })
    .join('');
  // Bound both raster dimensions, including maps with far-apart pins.
  const scale = Math.min(2, 4096 / Math.max(width, height));
  const paths = edges
    .map(
      ({ kind }, i) =>
        `<path stroke="${edgeColors[kind]}" d="${layout.edges['E' + i]}"/>`
    )
    .join('');
  const cards = nodes
    .map((n) => {
      const { x, y, width: w, height: h } = layout.nodes[n.id];
      const name = Array.from(n.name);
      const label =
        name.length > 20 ? `${name.slice(0, 19).join('')}…` : n.name;
      return `<g transform="translate(${x} ${y})">
      <rect width="${w}" height="${h}" rx="10" fill="#fff" stroke="#bdcfe3"/>
      <text x="14" y="27" fill="#2264ae" font-size="12">${n.id}  ·  ${n.kind.toUpperCase()}</text>
      <text x="14" y="56" font-size="15" font-weight="bold">${label}</text>
    </g>`;
    })
    .join('');
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${Math.ceil(width * scale)}" height="${Math.ceil(height * scale)}" viewBox="0 0 ${width} ${height}" font-family="sans-serif" fill="#132d4b">
    <rect width="100%" height="100%" fill="#f3f7fc"/>
    <text x="24" y="40" font-size="18" font-weight="bold">Network map</text>
    <text x="${width - 24}" y="40" text-anchor="end" font-size="14">${nodes.length} nodes  ·  ${edges.length} links</text>
    <g stroke-width="2.5" stroke-linejoin="round" fill="none">${paths}</g>
    ${legend}
    ${cards}
  </svg>`;
}

export function buildExport(
  format: ExportFormat,
  graph: ExportGraph,
  named: boolean,
  body?: DiagramBody
) {
  const data = project(graph, named);
  if (format === 'json') {
    if (!body) throw new Error('Infrastructure is required for JSON export.');
    return portable(body, data);
  }
  return {
    content:
      format === 'csv' || format === 'md'
        ? inventory(data, format === 'md')
        : schematic(data),
    nodes: data.nodes.length,
    edges: data.edges.length,
  };
}
