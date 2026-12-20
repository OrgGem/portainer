import { DiagramBody, ExportGraph } from './diagram';
import { buildExport } from './diagramExportData';
import { parseDiagramImport } from './diagramValidation';

const from = 'device/private-switch';
const to = 'device/private-server';
const docker = '25/container/f42d2e86';
const graph: ExportGraph = {
  nodes: [
    { key: from, name: 'Switch-Paris', kind: 'switch' },
    { key: to, name: 'internal.example.com', kind: 'server' },
    { key: docker, name: '/var/lib/postgres', kind: 'container' },
  ],
  edges: [
    { from, to, kind: 'fiber', label: '10.11.0.1' },
    { from: to, to: docker, kind: 'logical', label: 'token' },
    { from: to, to: 'missing', kind: 'logical', label: 'token' },
  ],
};

const body: DiagramBody = {
  version: 1,
  name: 'secret',
  environmentIds: [25],
  devices: [
    {
      id: 'private-switch',
      name: 'Switch-Paris',
      parentId: '',
      kind: 'switch',
      ports: [{ name: 'sensitive', vlan: 23 }],
      note: 'secret',
    },
    {
      id: 'private-server',
      name: 'internal.example.com',
      parentId: '',
      kind: 'server',
      ports: [],
      note: 'secret',
    },
    {
      id: 'excluded',
      name: 'hidden',
      parentId: '',
      kind: 'site',
      ports: [],
      note: '',
    },
  ],
  links: graph.edges.slice(0, 2).map((edge, i) => ({
    ...edge,
    kind: i ? 'logical' : 'fiber',
    id: 'private' + i,
    fromPort: i ? '' : 'sensitive',
    toPort: '',
    vlan: 23,
  })),
  positions: { [from]: { x: 23, y: 25 }, [docker]: { x: 2, y: 3 } },
};

it.each(['svg', 'png', 'csv', 'md', 'json'] as const)(
  'aliases before rendering %s and omits hidden resources',
  (format) => {
    const { content, nodes, edges } = buildExport(format, graph, false, body);
    expect(content).not.toMatch(
      /Switch-Paris|secret|private|example|10\.11|f42d2|sensitive|token|postgres|hidden|missing|excluded/
    );
    expect(content).toContain('Switch 1');
    expect(nodes).toBe(format === 'json' ? 2 : 3);
    expect(edges).toBe(format === 'json' ? 1 : 2);
  }
);

it('remaps manual IDs and ports consistently, omits Docker links, notes and environment IDs', () => {
  const result = JSON.parse(buildExport('json', graph, false, body).content);
  const [a, b] = result.devices;
  expect(result.version).toBe(1);
  expect(result.environmentIds).toBeUndefined();
  expect(a.note).toBe('');
  expect(a.ports[0].vlan).toBe(23);
  expect(result.links).toMatchObject([
    {
      from: 'device/' + a.id,
      to: 'device/' + b.id,
      fromPort: a.ports[0].name,
      vlan: 23,
    },
  ]);
  expect(result.positions).toEqual({ ['device/' + a.id]: { x: 23, y: 25 } });
});

it.each(['svg', 'csv', 'md', 'json'] as const)(
  'shows opted-in plain names only in %s without interpreting formulas, HTML or URLs',
  (format) => {
    const bad = [
      '=danger',
      '-danger',
      ' @danger',
      '+danger',
      '\tdanger',
      '<script>alert("danger")</script>',
      'https://danger/path',
      'danger.local',
      '/danger',
      'x|danger',
      '192.168.3.4',
      'fe80::f33',
    ];
    const { content } = buildExport(
      format,
      {
        nodes: [
          ...graph.nodes,
          ...bad.map((name, i) => ({ key: String(i), name, kind: '<danger>' })),
        ],
        edges: [...graph.edges, { from, to, kind: 'danger', label: 'danger' }],
      },
      true,
      body
    );
    expect(content).toContain('Switch-Paris');
    expect(content).not.toMatch(
      /danger|postgres|example|192\.168|fe80|<script|<image|<metadata|onload=|href=/
    );
  }
);

it('renders valid, static SVG identical to the PNG source', () => {
  const svg = buildExport('svg', graph, true).content;
  const parsed = new DOMParser().parseFromString(svg, 'image/svg+xml');
  expect(parsed.documentElement.nodeName).toBe('svg');
  expect(parsed.querySelectorAll('path')).toHaveLength(2);
  expect(svg).toEqual(buildExport('png', graph, true).content);
});

it('imports exported infrastructure into a new environment scope', () => {
  const { content } = buildExport('json', graph, true, body);
  expect(parseDiagramImport(content, [26])).toMatchObject({
    environmentIds: [26],
    devices: [{ name: 'Switch-Paris' }, { name: 'Server 2' }],
    links: [{ fromPort: 'Port 1', toPort: '' }],
  });
});
