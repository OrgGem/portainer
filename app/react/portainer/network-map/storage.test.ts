import { filterGraph, inventory } from './graph';
import { addStorage, safeMounts, safeVolumeList } from './storage';
import { projectTopology } from './topology';

const local = { Id: 1, Name: 'Local', Type: 1 };
const agent = { Id: 3, Name: 'Agent', Type: 2 };
const volume = { Name: 'app-data', Driver: 'local' };
const data = {
  Type: 'volume' as const,
  Name: volume.Name,
  Destination: '/data',
  Source: '/var/lib/docker/volumes/private/data',
  RW: true,
};
const bind = {
  Type: 'bind' as const,
  Source: '/private/config',
  Destination: '/config',
  RW: false,
};
const app = {
  Id: 'app-1',
  Mounts: [data, bind],
  Labels: {
    'com.docker.compose.project': 'shop',
    'com.docker.compose.service': 'web',
  },
};

test('keeps only mount targets, access and non-reserved volume metadata', () => {
  const reserved = [
    'portainer-traffic-private-conf',
    'portainer-traffic-private-bridge',
    'portainer-traffic-private-ctl',
    'portainer-vector-private-config',
    'portainer_data',
    '/private/volume',
  ];
  const container = {
    Id: 'one',
    Mounts: [
      data,
      { ...bind, Name: 'private-bind' },
      ...reserved.map((Name) => ({ ...data, Name })),
      { ...data, Type: 'tmpfs' as const },
      { ...data, Destination: '' },
    ],
  };
  expect(safeMounts(container)).toEqual([
    { type: 'volume', name: 'app-data', target: '/data', readOnly: false },
    { type: 'bind', target: '/config', readOnly: true },
  ]);
  const list = safeVolumeList({
    Volumes: [
      {
        ...volume,
        Mountpoint: data.Source,
        Options: { password: 'private' },
        Labels: { owner: 'private' },
        Portainer: { Agent: { NodeName: 'worker-1' } },
      },
      ...reserved.map((Name) => ({ Name })),
    ],
  });
  expect(list).toEqual([{ ...volume, NodeName: 'worker-1' }]);
  expect(JSON.stringify(inventory(agent, [], [container]))).not.toContain(
    'private'
  );
  expect(safeMounts({})).toEqual([]);
  expect(safeVolumeList({ Volumes: null })).toEqual([]);
});

test('shares a named volume between replicas but keeps bind targets per container', () => {
  const original = inventory(local, [], [app, { ...app, Id: 'app-2' }]);
  const result = addStorage(original, [volume, { Name: 'unused' }]);
  expect(original.nodes).toHaveLength(2);
  expect(original.edges).toHaveLength(0);
  expect(result.nodes.filter((n) => n.kind === 'volume')).toHaveLength(1);
  expect(result.nodes.filter((n) => n.kind === 'bind')).toHaveLength(2);
  expect(new Set(result.nodes.map((n) => n.key)).size).toBe(5);
  expect(result.edges.map((e) => e.detail)).toEqual([
    '/data · RW',
    '/config · RO',
    '/data · RW',
    '/config · RO',
  ]);
  expect(result.edges[0].to).toBe(result.edges[2].to);
  expect(result.edges.every((e) => result.nodes.includes(e.to))).toBe(true);
  const graph = projectTopology([result], [], 'stacks');
  expect(graph.edges).toHaveLength(3);
  expect(graph.edges[0]).toMatchObject({
    kind: 'storage',
    to: { name: 'app-data', driver: 'local' },
    count: 2,
  });
  expect(filterGraph(graph, '/data', false, false).edges).toHaveLength(1);
  expect(JSON.stringify(graph)).not.toContain('private');
});

test('isolates identical names on different environments and different Agent nodes', () => {
  const rows = ['node-a', 'node-b'].map((NodeName) => ({
    ...volume,
    NodeName,
  }));
  const a = addStorage(inventory(local, [], [app]), [volume]);
  const b = addStorage(
    inventory(
      agent,
      [],
      rows.map(({ NodeName }) => ({
        ...app,
        Id: NodeName,
        Portainer: { Agent: { NodeName } },
      }))
    ),
    rows
  );
  const graph = projectTopology([a, b], [], 'networks');
  const volumes = graph.nodes.filter((n) => n.kind === 'volume');
  expect(new Set(volumes.map((n) => n.key)).size).toBe(3);
  graph.edges.forEach(({ from, to }) => {
    expect(to.host.Id).toBe(from.host.Id);
    expect(to.nodeName).toBe(from.nodeName);
  });
});

test('does not infer missing, mismatched or ambiguous volumes or unknown write access', () => {
  const node = { ...app, Mounts: [data, { ...bind, RW: undefined }] };
  const input = inventory(agent, [], [node]);
  const other = { ...volume, NodeName: 'other' };
  expect(addStorage(input, []).edges).toMatchObject([
    { kind: 'storage', detail: '/config · Access unknown' },
  ]);
  expect(
    addStorage(input, [other, { ...volume, NodeName: 'second' }]).edges
  ).toHaveLength(1);
  const scoped = inventory(
    agent,
    [],
    [{ ...node, Portainer: { Agent: { NodeName: 'first' } } }]
  );
  expect(addStorage(scoped, [other]).edges).toHaveLength(1);
});

test('deduplicates repeated targets but preserves distinct paths to one volume', () => {
  const node = {
    ...app,
    Mounts: [bind, bind, data, { ...data, Destination: '/archive', RW: false }],
  };
  const result = addStorage(inventory(local, [], [node]), [volume]);
  expect(result.edges.map((edge) => edge.detail)).toEqual([
    '/config · RO',
    '/data · RW',
    '/archive · RO',
  ]);
  expect(result.edges[1].to).toBe(result.edges[2].to);
  expect(result.edges.every((edge) => result.nodes.includes(edge.to))).toBe(
    true
  );
});
