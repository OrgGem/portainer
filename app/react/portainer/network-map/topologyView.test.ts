import { inventory, linksLabel } from './graph';
import { projectTopology } from './topology';
import { foldStacks, layer, neighborhood, stackKey } from './topologyView';

const local = { Id: 1, Name: 'Local', Type: 1 };
const agent = { Id: 2, Name: 'Agent', Type: 2 };

function replica(id: string, service: string, target?: string) {
  return {
    Id: id,
    Names: ['/' + id],
    Labels: {
      'com.docker.compose.project': 'shop',
      'com.docker.compose.service': service,
      ...(target && { [linksLabel]: target }),
    },
  };
}

test('follows incoming declarations through cycles without treating shared membership or annotations as impact', () => {
  const shared = { Networks: { bridge: { NetworkID: 'bridge' } } };
  const api = replica('api-1', 'api', '1/shop/proxy');
  const data = inventory(
    local,
    [{ Id: 'bridge', Name: 'bridge' }],
    [
      { ...replica('db-1', 'db', '1/shop/storage'), NetworkSettings: shared },
      {
        ...api,
        Labels: {
          ...api.Labels,
          'com.docker.compose.depends_on': 'db:service_started:false',
        },
      },
      replica('web-1', 'web', '1/shop/api'),
      replica('proxy-1', 'proxy', '1/shop/web'),
      replica('storage-1', 'storage'),
      { Id: 'peer', NetworkSettings: shared },
      { Id: 'sidecar', HostConfig: { NetworkMode: 'container:db-1' } },
    ]
  );
  const { nodes, edges } = projectTopology(
    [data],
    [
      {
        from: '1/container/peer',
        to: '1/container/db-1',
        label: 'documentation',
      },
    ],
    'stacks'
  );
  const root = nodes.find((n) => n.name === 'db')!.key;
  const impact = neighborhood(nodes, edges, root, 'impact');
  expect(impact.nodes.map((n) => n.name).sort()).toEqual([
    'api',
    'db',
    'proxy',
    'web',
  ]);
  expect(impact.edges.map(layer).sort()).toEqual([
    'declared',
    'declared',
    'declared',
    'dependency',
  ]);
  expect(
    neighborhood(nodes, edges, root, 'one')
      .nodes.map((n) => n.name)
      .sort()
  ).toEqual(['api', 'bridge', 'db', 'peer', 'sidecar', 'storage']);
  expect(neighborhood(nodes, edges, root, 'two').nodes).toHaveLength(
    nodes.length
  );
  expect(neighborhood(nodes, edges, 'removed', 'one')).toEqual({
    nodes,
    edges,
  });
  expect(neighborhood(nodes, edges, root, 'all')).toEqual({ nodes, edges });
  expect(edges.map(layer)).toEqual(
    expect.arrayContaining(['membership', 'namespace'])
  );
});

test('impact from a specific replica follows service declarations across environments without selecting its siblings', () => {
  const front = inventory(
    local,
    [],
    [
      replica('web', 'web', '1/shop/api'),
      replica('api-1', 'api', '2/shop/db'),
      replica('api-2', 'api', '2/shop/db'),
    ]
  );
  const back = inventory(
    agent,
    [],
    [replica('db-1', 'db'), replica('db-2', 'db')]
  );
  const { nodes, edges } = projectTopology([front, back], [], 'networks');
  const impact = neighborhood(nodes, edges, '2/container/db-1', 'impact');
  expect(
    impact.nodes
      .filter((n) => !n.members)
      .map((n) => n.name)
      .sort()
  ).toEqual(['api-1', 'api-2', 'db-1', 'web']);
  expect(impact.edges).toHaveLength(3);
  expect(impact.edges.every((e) => e.to.members?.length === 2)).toBe(true);
});

test('folds only the requested stack, merges counts by direction and layer and preserves unrelated self links', () => {
  const oneOff = replica('run', 'api');
  const front = inventory(
    local,
    [],
    [
      replica('api-1', 'api', '2/shop/db'),
      replica('api-2', 'api', '2/shop/db'),
      replica('worker', 'worker', '2/shop/db,1/shop/api'),
      {
        ...oneOff,
        Labels: { ...oneOff.Labels, 'com.docker.compose.oneoff': 'True' },
      },
      { Id: 'swarm', Labels: { 'com.docker.stack.namespace': 'shop' } },
    ]
  );
  const back = inventory(
    agent,
    [],
    [replica('db-1', 'db', '1/shop/api'), replica('db-2', 'db')]
  );
  const { nodes, edges } = projectTopology(
    [front, back],
    [
      { from: '1/container/api-1', to: '2/container/db-1', label: 'Manual' },
      {
        from: '2/container/db-1',
        to: '2/container/db-2',
        label: 'Same service',
      },
    ],
    'stacks'
  );
  const key = stackKey(nodes.find((n) => n.name === 'api')!)!;
  const folded = foldStacks(nodes, edges, new Set([key]));
  const group = folded.nodes.find((n) => n.folded === key)!;
  expect(group.members?.map((n) => n.name).sort()).toEqual([
    'api-1',
    'api-2',
    'worker',
  ]);
  expect(
    folded.nodes
      .filter((n) => !n.folded)
      .map((n) => n.name)
      .sort()
  ).toEqual(['db', 'run', 'swarm']);
  expect(folded.edges).toHaveLength(4);
  expect(folded.edges).toEqual(
    expect.arrayContaining([
      expect.objectContaining({ from: group, kind: 'declared', count: 3 }),
      expect.objectContaining({ from: group, kind: 'manual', count: 1 }),
      expect.objectContaining({ to: group, kind: 'declared', count: 1 }),
    ])
  );
  const self = edges.find((e) => e.detail === 'Same service')!;
  expect(folded.edges).toContain(self);
  expect(foldStacks(nodes, edges, new Set())).toEqual({ nodes, edges });
  expect(
    edges.find((e) => e.from.name === 'api' && e.kind === 'declared')?.count
  ).toBe(2);
});
