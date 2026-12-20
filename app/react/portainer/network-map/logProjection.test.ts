import { inventory } from './graph';
import {
  addLogMappings,
  LogRule,
  LogSnapshot,
  matchStacks,
} from './logProjection';
import { projectTopology } from './topology';
import { neighborhood, projectLinks } from './topologyView';

const host = { Id: 1, Name: 'Local', Type: 1 };
const stack = { ID: 2, CreationDate: 77, Name: 'shop', Status: 1 };
const data = inventory(
  host,
  [],
  [
    ...['web', 'web', 'db', 'skip', 'once'].map((service, i) => ({
      Id: String(i),
      Labels: {
        'com.docker.compose.project': 'shop',
        'com.docker.compose.service': service,
        'com.docker.compose.oneoff': String(service === 'once'),
        'io.portainer.log-export.exclude': String(service === 'skip'),
      },
    })),
    { Id: 'alone' },
    { Id: 'vector', State: 'running', Names: ['/vector-1'] },
  ]
);
const log: LogRule = {
  ID: 'default',
  SourceID: 'stack/2/77',
  Service: '',
  DestinationID: 'local',
  Kind: 'Host',
  Enabled: true,
  Status: 'Enabled',
};
const web = { ...log, ID: 'web', Service: 'web' };
const snapshot: LogSnapshot = {
  Managed: true,
  ContainerID: 'vector',
  SyncState: 'Pending',
  DesiredRevision: 4,
  AppliedRevision: 3,
  LastVerified: 10,
  Rules: [log, web],
};
function project(rules: LogRule[], stacks = [stack]) {
  return addLogMappings(matchStacks(data, stacks), {
    ...snapshot,
    Rules: rules,
  });
}
test('keeps rule-specific sources and targets separate and distinguishes sync from container state', () => {
  const output = project([
    log,
    web,
    { ...web, Kind: 'Loki', ID: 'loki', DestinationID: 'search' },
  ]);
  expect(data.nodes.some((n) => n.managedStack)).toBe(false);
  expect(
    output.edges.filter((e) => e.to.id === 'default').map((e) => e.from.id)
  ).toEqual(['2']);
  const graph = projectTopology([output], [], 'stacks');
  expect(graph.edges.find((e) => e.to.id === 'web')).toMatchObject({
    count: 2,
    from: { managedStack: stack },
  });
  expect(graph.nodes.filter((n) => n.kind === 'destination')).toHaveLength(2);
  const pipeline = graph.nodes.find(
    (n) => n.kind === 'collector' && n.id === 'web'
  )!;
  expect(pipeline.details).toEqual(
    expect.arrayContaining([
      'Applied revision · 3',
      'Desired revision · 4',
      'Recorded sync · Pending',
      'Collector · vector-1 · running',
    ])
  );
  const links = projectLinks(graph.edges, 'shop');
  expect(links).toHaveLength(6);
  expect(
    neighborhood(graph.nodes, graph.edges, pipeline.key, 'impact').edges
  ).toHaveLength(0);
});
test('an enabled stack default ignores draft service overrides, a draft default respects them', () => {
  const draft = { ...web, Enabled: false, Status: 'Draft' };
  expect(
    project([log, draft]).edges.filter((e) => e.to.id === log.ID)
  ).toHaveLength(3);
  expect(
    project([{ ...log, Enabled: false }, draft]).edges.filter(
      (e) => e.to.id === log.ID
    )
  ).toHaveLength(1);
});
test('does not infer log connections to recreated, ambiguous, excluded or one-off sources', () => {
  [
    project([log], [{ ...stack, CreationDate: 78 }]),
    project([log], [stack, { ...stack, ID: 7 }]),
    project([{ ...log, Service: 'skip' }]),
    project([{ ...log, Service: 'once' }]),
    project([{ ...log, SourceID: 'container/0' }]),
  ].forEach((out) => {
    expect(out.missing).toBe(1);
    expect(out.edges.some((e) => e.from.kind === 'container')).toBe(false);
  });
});
test('keeps standalone container bindings and removes deleted mappings on refresh', () => {
  const out = project([
    { ...log, SourceID: 'container/alone', Kind: 'Elasticsearch' },
  ]);
  expect(out.edges[0].from.id).toBe('alone');
  expect(out.edges[1].to.name).toContain('Elasticsearch');
  expect(project([]).edges).toEqual([]);
});

test('compares acknowledged container IDs to running replicas even if their names and counts match', () => {
  const active = {
    ...data,
    nodes: data.nodes.map((n) => ({ ...n, running: true })),
  };
  const out = addLogMappings(matchStacks(active, [stack]), {
    ...snapshot,
    Rules: [{ ...web, AppliedContainers: ['0', 'removed'] }],
  });
  const pipeline = out.nodes.find((n) => n.kind === 'collector')!;
  expect(pipeline.details).toContain('Last applied · 1 of 2 running sources');
  expect(pipeline.details).toContain(
    'Mapping differs from current Docker inventory'
  );
  expect(out.edges[0].detail).toContain('In last applied revision');
  expect(out.edges[1].detail).toContain('Not in last applied revision');
});

test('Elasticsearch pipeline links reflect only selected Docker IDs and never follow a replacement', () => {
  const selected = {
    ...log,
    Kind: 'Elasticsearch' as const,
    ContainerIDs: ['1'],
  };
  const live = project([selected]);
  expect(
    live.edges.filter((e) => e.to.id === selected.ID).map((e) => e.from.id)
  ).toEqual(['1']);
  const replaced = project([{ ...selected, ContainerIDs: ['missing'] }]);
  expect(replaced.edges.some((e) => e.from.kind === 'container')).toBe(false);
  expect(replaced.missing).toBe(1);
});
