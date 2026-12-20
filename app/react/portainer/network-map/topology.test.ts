import { filterGraph, Host, inventory, linksLabel } from './graph';
import { projectTopology } from './topology';

const edge: Host = { Id: 1, Name: 'Edge', Type: 1 };
const data: Host = { Id: 2, Name: 'Data', Type: 2 };
const network = {
  Id: 'net',
  Name: 'shared',
  Driver: 'bridge',
  Attachable: true,
  Internal: true,
  IPAM: {
    Config: [
      { Subnet: '172.19.0.0/24', Gateway: '172.19.0.1' },
      { Subnet: 'fd00::/64', Gateway: 'fd00::1' },
    ],
  },
};

function replica(service: string, index: number, labels = {}) {
  return {
    Id: `${service}-${index}`,
    Names: [`/shop-${service}-${index}`],
    State: 'running',
    Labels: {
      'com.docker.compose.project': 'shop',
      'com.docker.compose.service': service,
      ...labels,
    },
    NetworkSettings: {
      Networks: {
        shared: {
          NetworkID: network.Id,
          IPAddress: `172.19.0.${index}`,
          GlobalIPv6Address: `fd00::${index}`,
        },
      },
    },
  };
}

test('a 20 × 20 dependency remains one service relationship with one record per source replica', () => {
  const current = inventory(
    edge,
    [network],
    Array.from({ length: 20 }, (_, i) => [
      replica('api', i + 2, {
        'com.docker.compose.depends_on': 'db:service_healthy:false',
      }),
      replica('db', i + 22),
    ]).flat()
  );
  const grouped = projectTopology([current], [], 'stacks');
  expect(grouped.nodes).toHaveLength(3);
  expect(grouped.edges).toHaveLength(3);
  const dependency = grouped.edges.find((e) => e.kind === 'dependency');
  expect(dependency).toMatchObject({
    from: { name: 'api' },
    to: { name: 'db' },
    count: 20,
    targetCount: 20,
  });
  expect(dependency?.evidence).toHaveLength(20);
  expect(
    grouped.edges.find((e) => e.kind === 'membership' && e.from.name === 'api')
      ?.evidence?.[0]
  ).toMatchObject({
    from: { id: 'api-2' },
    to: { id: 'net' },
    detail: '172.19.0.2 · fd00::2',
  });
  expect(filterGraph(grouped, 'SHOP-api-11', false, false).edges).toHaveLength(
    2
  );
  expect(filterGraph(grouped, 'fd00::20', false, false).edges).toHaveLength(1);
  const exact = projectTopology([current], [], 'networks');
  expect(exact.nodes).toHaveLength(42);
  expect(exact.edges).toHaveLength(60);
  const target = exact.nodes.find((n) => n.members);
  expect(target?.members).toHaveLength(20);
  expect(target?.summary).toContain('Service target');
  expect(exact.edges.filter((e) => e.to === target)).toHaveLength(20);
  expect(current.nodes).toHaveLength(41);
});

test('keeps evidence for partial declarations and exact targets distinct across environments', () => {
  const app = inventory(
    edge,
    [network],
    [
      replica('api', 10),
      replica('api', 2, {
        [linksLabel]: '2/shop/db, 2/@container/shop-db-4, 3/shop/db',
      }),
      replica('db', 7),
    ]
  );
  const db = inventory(
    data,
    [network],
    [
      replica('db', 4),
      replica('db', 5),
      replica('db', 6, { 'com.docker.compose.oneoff': 'True' }),
    ]
  );
  const { nodes, edges, missing } = projectTopology([app, db], [], 'stacks');
  expect(missing).toBe(1);
  expect(nodes.filter((n) => n.name === 'db')).toHaveLength(2);
  expect(nodes.filter((n) => n.name === 'shared')).toHaveLength(2);
  expect(nodes.find((n) => n.oneOff)).toMatchObject({ name: 'shop-db-6' });
  const declared = edges.filter((e) => e.kind === 'declared');
  expect(declared).toHaveLength(2);
  expect(declared[0]).toMatchObject({
    count: 1,
    targetCount: 2,
    detail: '2/shop/db',
  });
  expect(declared[0].from.members?.map((n) => n.id)).toEqual([
    'api-2',
    'api-10',
  ]);
  expect(declared[1]).toMatchObject({
    count: 1,
    targetCount: 1,
    detail: '2/@container/shop-db-4',
  });
  expect(declared[1].evidence).toMatchObject([
    { from: { id: 'api-2' }, to: { id: 'db-4', host: data } },
  ]);
});

test('keeps service identity stable over recreation while manual links stay with exact Docker IDs', () => {
  const api = replica('api', 2);
  const current = inventory(edge, [network], [api]);
  const next = inventory(edge, [network], [{ ...api, Id: 'replacement' }]);
  const links = [
    { from: '1/container/api-2', to: '1/network/net', label: 'private link' },
  ];
  const before = projectTopology([current], links, 'stacks');
  const after = projectTopology([next], links, 'stacks');
  expect(before.nodes.find((n) => n.service)?.key).toBe(
    after.nodes.find((n) => n.service)?.key
  );
  expect(before.edges.some((e) => e.kind === 'manual')).toBe(true);
  expect(after.edges.some((e) => e.kind === 'manual')).toBe(false);
});

test('keeps safe port and IPAM metadata, and leaves shared namespaces attached to an exact owner', () => {
  const inv = inventory(
    edge,
    [network],
    [
      {
        ...replica('api', 2, { unrelated: 'private' }),
        Command: 'private',
        Status: 'Up 1 hour (healthy)',
        Image: 'api:1',
        Ports: [
          {
            IP: '127.0.0.1',
            PublicPort: 15432,
            PrivatePort: 5432,
            Type: 'tcp',
          },
          { IP: '::', PublicPort: 8080, PrivatePort: 8080, Type: 'udp' },
          { PrivatePort: 8125, Type: 'udp' },
        ],
      },
      { Id: 'sidecar', HostConfig: { NetworkMode: 'container:api-2' } },
      { Id: 'host', HostConfig: { NetworkMode: 'host' } },
      { Id: 'none', HostConfig: { NetworkMode: 'none' } },
      {
        Id: 'swarm',
        Labels: {
          'com.docker.stack.namespace': 'shop',
          'com.docker.swarm.service.name': 'shop_api',
        },
      },
    ]
  );
  expect(JSON.stringify(inv)).not.toContain('private"');
  const map = projectTopology([inv], [], 'stacks');
  expect(map.nodes.find((n) => n.id === 'net')).toMatchObject({
    scope: undefined,
    driver: 'bridge',
    subnets: ['172.19.0.0/24', 'fd00::/64'],
    gateways: ['172.19.0.1', 'fd00::1'],
    attachable: true,
    internal: true,
  });
  expect(
    filterGraph(map, '127.0.0.1:15432', false, false).nodes.find(
      (n) => n.service
    )?.ports
  ).toEqual([
    '127.0.0.1:15432 → 5432/tcp',
    '[::]:8080 → 8080/udp',
    '8125/udp · unpublished',
  ]);
  expect(map.edges.find((e) => e.sharedNamespace)).toMatchObject({
    from: { id: 'sidecar' },
    to: { name: 'api' },
    evidence: [{ to: { id: 'api-2' } }],
  });
  expect(map.nodes.map((n) => n.networkMode)).toContain('host');
  expect(map.nodes.map((n) => n.networkMode)).toContain('none');
  expect(map.nodes.find((n) => n.id === 'swarm')).toMatchObject({
    stack: 'shop',
    serviceName: 'shop_api',
  });
});
