import {
  connect,
  filterGraph,
  Host,
  inventory,
  isCrossHost,
  linksLabel,
} from './graph';

const local: Host = { Id: 1, Name: 'Local', Type: 1 };
const agent: Host = { Id: 2, Name: 'Agent', Type: 2 };
const bridge = {
  Id: 'bridge-1',
  Name: 'app',
  Driver: 'bridge',
  Scope: 'local',
  IPAM: { Config: [{ Subnet: '172.20.0.0/16' }] },
};
const overlay = {
  Id: 'overlay-1',
  Name: 'shared',
  Driver: 'overlay',
  Scope: 'swarm',
};
const app = {
  Id: 'web-1',
  Names: ['/web'],
  Labels: {
    'com.docker.compose.project': 'shop',
    'com.docker.compose.service': 'web',
  },
  NetworkSettings: {
    Networks: {
      app: {
        NetworkID: 'bridge-1',
        IPAddress: '172.20.0.2',
        GlobalIPv6Address: 'fd00::2',
      },
    },
  },
};

test('keeps identical Docker names, IDs and IP ranges on different hosts separate', () => {
  const hosts = [local, agent].map((h) => inventory(h, [bridge], [app]));
  const graph = connect(hosts, []);
  expect(graph.edges).toHaveLength(2);
  expect(new Set(graph.nodes.map((n) => n.key)).size).toBe(4);
  expect(graph.edges.some(isCrossHost)).toBe(false);
  expect(graph.edges[0]).toMatchObject({
    kind: 'membership',
    detail: '172.20.0.2 · fd00::2',
  });
  expect(filterGraph(graph, '', true, true).nodes).toHaveLength(0);
});

test('only a shared swarm overlay ID creates an automatic cross-host link', () => {
  const source = inventory(local, [overlay, overlay], []);
  const target = inventory(agent, [overlay], []);
  const graph = connect([source, target], []);
  expect(graph.nodes).toHaveLength(2);
  expect(graph.edges).toMatchObject([{ kind: 'overlay', detail: overlay.Id }]);
  [{ Id: 'other' }, { Scope: 'local' }, { Driver: 'bridge' }].forEach(
    (change) => {
      expect(
        connect([source, inventory(agent, [{ ...overlay, ...change }], [])], [])
          .edges
      ).toHaveLength(0);
    }
  );
});

test('matches network names only as an unambiguous fallback when no ID was supplied', () => {
  const noId = { ...app, NetworkSettings: { Networks: { app: {} } } };
  const other = { ...bridge, Id: 'other' };
  expect(inventory(local, [other], [noId]).edges).toHaveLength(1);
  expect(inventory(local, [bridge, other], [noId]).edges).toHaveLength(0);
  expect(inventory(local, [other], [app]).edges).toHaveLength(0);
  expect(inventory(local, [bridge, other], [app]).edges[0].to.id).toBe(
    bridge.Id
  );
});

test('resolves Compose dependencies only in their project and declarations across environments', () => {
  const database = {
    Id: 'db',
    Names: ['/pg'],
    Labels: {
      'com.docker.compose.project': 'shop',
      'com.docker.compose.service': 'db',
    },
  };
  const source = {
    ...app,
    Labels: {
      ...app.Labels,
      'com.docker.compose.depends_on': 'db:service_healthy:false',
      [linksLabel]:
        '2/shop/db, 2/shop/db, 2/@network/app, 3/@container/nohost, invalid',
      unrelated: 'not on map',
    },
  };
  const a = inventory(
    local,
    [bridge],
    [
      source,
      database,
      {
        ...database,
        Id: 'other',
        Labels: {
          ...database.Labels,
          'com.docker.compose.project': 'different',
        },
      },
    ]
  );
  const b = inventory(
    agent,
    [{ ...bridge, Labels: { [linksLabel]: '1/@container/web' } }],
    [database, { ...database, Id: 'replica', Names: ['/pg-2'] }]
  );
  const graph = connect([a, b], []);
  expect(JSON.stringify(graph)).not.toContain('not on map');
  expect(graph.edges.filter((e) => e.kind === 'dependency')).toMatchObject([
    { from: { id: 'web-1' }, to: { id: 'db', host: local } },
  ]);
  expect(graph.edges.filter(isCrossHost).map((e) => e.to.id)).toEqual([
    'db',
    'replica',
    'bridge-1',
    'web-1',
  ]);
  expect(graph.missing).toBe(2);
  expect(
    filterGraph(graph, 'fd00::2', false, false).nodes.map((n) => n.name)
  ).toEqual(['app', 'web']);
  expect(filterGraph(graph, 'REPLICA', true, false).nodes).toHaveLength(0);
  expect(filterGraph(graph, 'pg-2', true, false).edges).toHaveLength(1);
});

test('manual notes are scoped to exact Docker resources and never migrate by name', () => {
  const a = inventory(local, [bridge], []);
  const b = inventory(agent, [bridge], []);
  const links = [
    { from: a.nodes[0].key, to: b.nodes[0].key, label: 'Private tunnel' },
  ];
  const graph = connect([a, b], links);
  expect(filterGraph(graph, 'tunnel', true, false).edges).toMatchObject([
    { kind: 'manual' },
  ]);
  expect(
    connect([a, inventory(agent, [{ ...bridge, Id: 'new' }], [])], links).edges
  ).toHaveLength(0);
  expect(filterGraph(connect([a], links), '', false, false).nodes).toHaveLength(
    0
  );
  expect(filterGraph(connect([a], links), '', false, true).nodes).toHaveLength(
    1
  );
});

test('connects container network_mode namespaces, scopes multi-node fallbacks, and deduplicates depends_on', () => {
  const netNodeA = {
    ...bridge,
    Id: 'bridge-a',
    Portainer: { Agent: { NodeName: 'node-a' } },
  };
  const netNodeB = {
    ...bridge,
    Id: 'bridge-b',
    Portainer: { Agent: { NodeName: 'node-b' } },
  };
  const stoppedOnA = {
    Id: 'stopped-a',
    Names: ['/stopped-a'],
    Portainer: { Agent: { NodeName: 'node-a' } },
    Labels: {
      'com.docker.compose.project': 'shop',
      'com.docker.compose.service': 'worker',
      'com.docker.compose.depends_on':
        'web:service_started:false,web:service_healthy:false',
    },
    NetworkSettings: { Networks: { app: {} } },
  };
  const webOnA = {
    ...app,
    Portainer: { Agent: { NodeName: 'node-a' } },
    NetworkSettings: { Networks: { app: { NetworkID: 'bridge-a' } } },
  };
  const sidecar = {
    Id: 'sidecar-1',
    Names: ['/sidecar'],
    HostConfig: { NetworkMode: 'container:web-1' },
  };
  const inv = inventory(
    agent,
    [netNodeA, netNodeB],
    [webOnA, stoppedOnA, sidecar]
  );
  const graph = connect([inv], [
    { from: '2/container/web-1', to: '2/container/web-1', label: 'self' },
  ]);
  expect(graph.missing).toBe(0);
  expect(
    graph.edges.filter((e) => e.from.id === 'stopped-a' && e.kind === 'membership')
  ).toMatchObject([{ to: { id: 'bridge-a' } }]);
  expect(
    graph.edges.filter((e) => e.from.id === 'stopped-a' && e.kind === 'dependency')
  ).toHaveLength(1);
  expect(
    graph.edges.filter((e) => e.from.id === 'sidecar-1')
  ).toMatchObject([{ to: { id: 'web-1' }, detail: 'shared network namespace' }]);
  expect(graph.edges.filter((e) => e.kind === 'manual')).toHaveLength(0);
});
