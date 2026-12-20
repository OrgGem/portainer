import type { Observed } from './observed';
import { flowRate } from './observedProjection';
import { filteredExport } from './diagramGraph';
import { filterGraph, inventory } from './graph';
import { matchStacks } from './logProjection';
import { projectTopology } from './topology';
import { addTraffic, Traffic } from './trafficProjection';

type Rule = Traffic['Routes'][number];
type Target = Rule['Targets'][number];

const stack = { ID: 12, Name: 'shop', CreationDate: 100, Status: 1 };
const primary: Target = {
  StackID: stack.ID,
  CreationDate: stack.CreationDate,
  Address: '',
  Service: 'web',
  Port: 8000,
  Weight: 100,
  Canary: false,
  TLS: false,
  Backup: false,
};
const external: Target = {
  ...primary,
  StackID: 0,
  CreationDate: 0,
  Address: '2001:db8::1',
  Port: 443,
  Service: '',
};
const rule: Rule = {
  ID: 'be_123',
  Kind: 'compose',
  Address: '127.0.0.1',
  Port: 8080,
  HTTPSPort: 0,
  Host: 'shop.example.org',
  Path: '/api',
  Maintenance: false,
  Redirect: false,
  Targets: [primary],
};

function gateway(...routes: Rule[]): Traffic {
  return {
    Installed: true,
    Status: 'Drift detected',
    Revision: 8,
    Created: 120,
    NetworkMode: 'bridge',
    ContainerID: 'gateway',
    Routes: routes,
  };
}

function docker(Id = 1, managed = true) {
  const input = inventory(
    { Id, Name: 'Local', Type: 1 },
    [],
    [
      { Id: 'gateway', State: 'running' },
      ...['web', 'web', 'next'].map((name, i) => ({
        Id: `id-${i}`,
        Labels: {
          'com.docker.compose.project': stack.Name,
          'com.docker.compose.service': name,
        },
      })),
    ]
  );
  return matchStacks(input, managed ? [stack] : []);
}

test('shares listeners, retains runtime state separately and links one service despite multiple replicas', () => {
  const input = docker();
  const original = JSON.stringify(input);
  const data = addTraffic(
    input,
    gateway(
      {
        ...rule,
        HTTPSPort: 8443,
        Redirect: true,
        Maintenance: true,
        Targets: [
          primary,
          { ...primary, Service: 'next', Port: 8001, Weight: 0, Canary: true },
        ],
      },
      {
        ...rule,
        ID: 'be_px_1',
        Kind: 'http_shared',
        Path: '/assets',
        Targets: [external],
      }
    )
  );
  expect(JSON.stringify(input)).toBe(original);
  expect(data.missing).toBe(0);
  const map = projectTopology([data], [], 'stacks');
  expect(map.nodes.filter((n) => n.kind === 'listener')).toHaveLength(2);
  expect(map.edges.filter((e) => e.from.id === 'gateway')).toHaveLength(2);
  expect(map.nodes.find((n) => n.name === 'HTTP :8080')?.details).toEqual([
    'Last applied revision #8',
    'Saved status · Drift detected',
    expect.stringContaining('Revision created'),
    'Gateway container · running',
  ]);
  expect(map.edges.filter((e) => e.from.name === 'HTTP :8080')).toHaveLength(2);
  expect(map.edges.some((e) => e.detail === 'HTTP 308 → HTTPS :8443')).toBe(
    true
  );
  expect(
    map.nodes.find((n) => n.name === 'shop.example.org/api')?.summary
  ).toContain('Maintenance');
  expect(map.edges.find((e) => e.to.name === 'web')).toMatchObject({
    kind: 'traffic',
    targetCount: 2,
    detail: 'Primary · web:8000 · 100% · Maintenance',
  });
  expect(map.edges.find((e) => e.to.name === 'next')?.detail).toContain(
    'Canary · next:8001 · 0%'
  );
  const full = projectTopology([data], [], 'networks');
  expect(full.edges.filter((e) => e.to.name === 'web')).toHaveLength(1);
  expect(filterGraph(full, '8001', false, false).edges).toHaveLength(1);
});

test('requires a matching managed stack ID, creation date, service and environment', () => {
  const data = addTraffic(
    docker(),
    gateway({
      ...rule,
      Targets: [
        { ...primary, CreationDate: 101 },
        { ...primary, StackID: 11 },
        { ...primary, Service: 'removed' },
      ],
    })
  );
  expect(data.missing).toBe(3);
  expect(data.nodes.find((n) => n.kind === 'route')?.details).toContain(
    'Unresolved stack #12 · Primary · removed:8000 · 100%'
  );
  const other = addTraffic(docker(2), gateway(rule));
  const map = projectTopology([data, other], [], 'stacks');
  expect(map.missing).toBe(3);
  expect(map.edges.filter((e) => e.to.name === 'web')).toMatchObject([
    { from: { host: { Id: 2 } }, to: { host: { Id: 2 } } },
  ]);
  expect(addTraffic(docker(1, false), gateway(rule)).missing).toBe(1);
});

test('separates TLS-SNI, TCP and dedicated HTTPS listeners, retaining backup and weight per target', () => {
  const data = addTraffic(docker(), {
    ...gateway(
      {
        ...rule,
        ID: 'sni',
        Kind: 'tls_sni',
        Path: '',
        Port: 5000,
        Targets: [external],
      },
      {
        ...rule,
        ID: 'tcp',
        Kind: 'tcp_dedicated',
        Host: '',
        Path: '',
        Port: 5001,
        Targets: [external],
      },
      {
        ...rule,
        ID: 'https',
        Kind: 'http_dedicated',
        Port: 0,
        HTTPSPort: 5002,
        Targets: [
          external,
          { ...external, Weight: 25, Backup: true, TLS: true },
        ],
      }
    ),
    NetworkMode: 'host',
    ContainerID: 'no-longer-present',
  });
  expect(
    data.nodes.filter((n) => n.kind === 'listener').map((n) => n.name)
  ).toEqual(['TLS :5000', 'TCP :5001', 'HTTPS :5002']);
  expect(data.nodes.find((n) => n.id === 'sni')?.name).toBe(
    'SNI · shop.example.org'
  );
  expect(data.nodes.find((n) => n.name === 'TLS :5000')?.details).toContain(
    'Gateway container not found in Docker inventory'
  );
  expect(data.nodes.filter((n) => n.kind === 'external')).toMatchObject([
    { name: '[2001:db8::1]:443' },
  ]);
  expect(data.edges.filter((e) => e.to.kind === 'external')).toHaveLength(4);
  expect(
    data.edges.filter((e) => e.from.id === 'https').map((e) => e.detail)
  ).toEqual([
    'Server 1 · Weight 100',
    'Server 2 · Weight 25 · Backup · Upstream TLS',
  ]);
});

test('does not project routes when the gateway or its applied rules are absent', () => {
  const input = docker();
  expect(addTraffic(input, gateway())).toBe(input);
  expect(addTraffic(input, { ...gateway(rule), Installed: false })).toBe(input);
});

const stats = {
  ID: rule.ID,
  Enabled: true,
  TCP: false,
  Count: 37,
  Bytes: 30500,
  DurationCount: 30,
  AverageMs: 14.5,
  P95Ms: 38,
  Http2xx: 34,
  Http3xx: 0,
  Http4xx: 2,
  Http5xx: 1,
  LastSeen: 555,
  CanaryCount: 2,
};
const observation: Observed = {
  EndpointID: 1,
  Revision: 8,
  ContainerID: 'gateway',
  Window: 300,
  From: 450,
  SampledAt: 600,
  Status: 'ok',
  Truncated: false,
  Skipped: 0,
  Routes: [stats],
};
function projectedActivity(changes: Partial<Observed> = {}) {
  const data = addTraffic(
    docker(),
    { ...gateway(rule), Status: 'Synced' },
    { ...observation, ...changes }
  );
  return data.nodes.find((n) => n.kind === 'route')?.activity;
}
test('keeps observed counts on one route across views, separate from targets and exports', () => {
  const live = { ...gateway(rule), Status: 'Synced' };
  const data = addTraffic(docker(), live, observation);
  const baseline = addTraffic(docker(), live);
  const agent = addTraffic(docker(2), live, observation);
  for (const mode of ['stacks', 'networks'] as const) {
    const map = projectTopology([data, agent], [], mode);
    const measured = map.nodes.filter((n) => n.activity?.measurement);
    expect(measured).toHaveLength(1);
    expect(measured[0]).toMatchObject({
      kind: 'route',
      host: { Id: 1 },
      summary: 'Compose ingress',
      activity: {
        caption: 'Observed · 37 req / 150s',
        measurement: { rate: '0.25', row: stats },
      },
    });
    expect(filteredExport(projectTopology([data], [], mode))).toEqual(
      filteredExport(projectTopology([baseline], [], mode))
    );
  }
});
test.each<Partial<Observed>>([
  { EndpointID: 2 },
  { Revision: 7 },
  { ContainerID: 'gateway2' },
  { Status: 'unavailable' },
  { Status: 'not_synced' },
  { Status: 'not_installed' },
  { Routes: [stats, stats] },
  { Routes: [{ ...stats, TCP: true }] },
  { Routes: [{ ...stats, ID: 'other' }] },
  { From: 600 },
  { From: 250 },
])(
  'ignores mismatched or absent samples without suppressing configuration %j',
  (changes) => {
    const activity = projectedActivity(changes);
    expect(activity).toBeDefined();
    expect(activity?.measurement).toBeUndefined();
    expect(JSON.stringify(activity)).not.toContain('30500');
  }
);
test('distinguishes incomplete coverage, disabled logging and no matching entries', () => {
  expect(
    projectedActivity({ Status: 'partial', Skipped: 1, Truncated: true })
  ).toMatchObject({
    caption: 'Partial · 37 req / 150s',
    measurement: {
      rate: '—',
      coverage: expect.stringContaining('Truncated · 1 skipped'),
    },
  });
  expect(projectedActivity({ Status: 'disabled' })?.caption).toBe(
    'Logging off'
  );
  expect(
    projectedActivity({ Routes: [{ ...stats, Enabled: false }] })?.measurement
  ).toBeUndefined();
  expect(
    projectedActivity({ Routes: [{ ...stats, Count: 0 }] })?.caption
  ).toContain('No entries');
  expect(
    flowRate(1, { ...observation, Window: 3600, From: 1000, SampledAt: 4600 })
  ).toBe('<0.001');
});
