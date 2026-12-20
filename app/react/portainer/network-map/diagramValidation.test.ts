import { Cable, Device } from './diagram';
import {
  maxDiagramBytes,
  parseDiagramImport,
  validateDiagram,
} from './diagramValidation';

const edge: Device = {
  id: 'edge',
  name: 'Edge',
  kind: 'router',
  parentId: '',
  note: 'Line one\nLine two',
  ports: [{ name: 'wan', vlan: 4094 }],
};
const core: Device = { ...edge, kind: 'switch', id: 'core', name: 'Core' };
const link: Cable = {
  id: 'uplink',
  kind: 'fiber',
  from: 'device/core',
  to: 'device/edge',
  fromPort: 'wan',
  toPort: 'wan',
  label: 'Uplink',
  vlan: 0,
};
const file = {
  version: 1 as const,
  name: 'Lab',
  devices: [edge, core],
  links: [link],
  positions: { 'device/core': { x: 0, y: 100000 } },
};
const body = { ...file, environmentIds: [1, 2] };

test('sets scope from the environment picker and preserves documented cable cycles', () => {
  const loop = {
    ...link,
    id: 'return',
    from: link.to,
    to: link.from,
    kind: 'logical',
  };
  const data = { ...file, links: [link, loop] };
  expect(parseDiagramImport(JSON.stringify(data), [2])).toEqual({
    ...data,
    environmentIds: [2],
  });
});

test('allows authorized Docker references in saved diagrams only', () => {
  const data = {
    links: [
      { ...link, to: '1/container/old', toPort: '' },
      {
        ...link,
        id: 'l2',
        from: '2/host',
        to: '1/network/a-b',
        fromPort: '',
        toPort: '',
      },
    ],
    positions: { '1/host': { x: 1, y: 2 } },
  };
  expect(validateDiagram({ ...body, ...data })).toBeUndefined();
  expect(
    validateDiagram({ ...body, ...data, environmentIds: [1] })
  ).toBeDefined();
  expect(() =>
    parseDiagramImport(JSON.stringify({ ...file, links: data.links }), [1, 2])
  ).toThrow(/two different nodes/);
  expect(() =>
    parseDiagramImport(
      JSON.stringify({ ...file, positions: data.positions }),
      [1, 2]
    )
  ).toThrow(/Positions/);
});

test('rejects excessive size, depth, malformed JSON and unexpected keys without recursive traversal', () => {
  expect(() =>
    parseDiagramImport('🗺'.repeat(maxDiagramBytes / 4 + 1), [1])
  ).toThrow(/512/);
  const deep = '['.repeat(30000) + ']'.repeat(30000);
  expect(() =>
    parseDiagramImport(JSON.stringify(file).replace('"Edge"', deep), [1])
  ).toThrow(/nested/);
  expect(() => parseDiagramImport('{', [1])).toThrow(/valid JSON/);
  expect(() =>
    parseDiagramImport(
      JSON.stringify(file).replace('"name":', '"__proto__":{}, "name":'),
      [1]
    )
  ).toThrow(/version 1/);
});

test('rejects duplicate fields even with escape sequences and ignores punctuation inside strings', () => {
  const quoted = { ...file, name: String.raw`Lab \"name\": [{{[[[ ]]}}]]` };
  const json = JSON.stringify(quoted);
  expect(parseDiagramImport(json, [1]).name).toBe(quoted.name);
  expect(() =>
    parseDiagramImport(
      json.replace('"kind":', '"k\\u0069nd": "vpn", "kind":'),
      [1]
    )
  ).toThrow(/duplicate/);
});

test.each([
  { version: 2 },
  { access: 'edit' },
  { environmentIds: [1] },
  { devices: [null] },
  { devices: new Array(201).fill(edge) },
  { links: [], devices: [edge, edge] },
  { devices: [{ ...edge, kind: 'script' }, core] },
  { devices: [{ ...edge, url: 'https://example.invalid' }, core] },
  { devices: [{ ...edge, name: ' Edge' }, core] },
  { devices: [{ ...edge, note: '\u0000' }, core] },
  { devices: [{ ...edge, id: ['edge'] }, core] },
  { devices: [{ ...edge, ports: new Array(65).fill(edge.ports[0]) }, core] },
  { devices: [{ ...edge, ports: [...edge.ports, ...edge.ports] }, core] },
  {
    devices: [
      { ...edge, kind: 'rack', parentId: 'core' },
      { ...core, kind: 'rack', parentId: 'edge' },
    ],
  },
  { links: [{ ...link, to: link.from }] },
  { links: [{ ...link, fromPort: 'missing' }] },
  { links: [{ ...link, vlan: 4095 }] },
  { links: [link, { ...link, kind: 'copper', id: 'busy' }] },
  { links: [link, { ...link, kind: 'logical' }] },
  { positions: { 'device/missing': { x: 1, y: 1 } } },
  { positions: { 'device/core': { x: 1.1, y: 1 } } },
  { positions: { 'device/core': { x: 0, y: 100001 } } },
  { positions: { 'device/core': { x: 0, y: 1, extra: 1 } } },
])('rejects invalid diagram #%#', (invalid) => {
  expect(() =>
    parseDiagramImport(JSON.stringify({ ...file, ...invalid }), [1])
  ).toThrow();
});
