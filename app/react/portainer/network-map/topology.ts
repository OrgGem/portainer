import {
  Edge,
  Inventory,
  LocalLink,
  Resource,
  resolveInventory,
} from './graph';

export type TopologyNode = Resource & { members?: Resource[] };

export type TopologyEdge = Edge & {
  from: TopologyNode;
  to: TopologyNode;
  count?: number;
  targetCount?: number;
  evidence?: { from: Resource; to: TopologyNode; detail: string }[];
};

export type Topology = {
  nodes: TopologyNode[];
  edges: TopologyEdge[];
  missing: number;
};

function serviceNode(
  address: string,
  replicas: Resource[],
  hub: boolean
): TopologyNode {
  const members = [...replicas].sort(
    (a, b) =>
      a.name.localeCompare(b.name, undefined, { numeric: true }) ||
      a.id.localeCompare(b.id)
  );
  const { host, project, stack, serviceName } = members[0];
  const running = members.filter((m) => m.running).length;
  const ports = Array.from(new Set(members.flatMap((m) => m.ports || [])));
  const images = Array.from(new Set(members.flatMap((m) => m.image || [])));
  return {
    key: `${host.Id}/service/${project}/${serviceName}`,
    id: address,
    name: serviceName || address,
    host,
    kind: 'container',
    project,
    stack,
    serviceName,
    service: address,
    address,
    members,
    managedStack: members[0].managedStack,
    summary: `${hub ? 'Service target' : project} · ${running}/${members.length} running`,
    running: running === members.length,
    image: images.length === 1 ? images[0] : undefined,
    ports,
    details: [...images, ...ports],
  };
}

type Group = {
  from: TopologyNode;
  to: TopologyNode;
  kind: Edge['kind'];
  sharedNamespace?: boolean;
  evidence: NonNullable<TopologyEdge['evidence']>;
};

function aggregate(group: Group): TopologyEdge {
  const { evidence } = group;
  const count = new Set(evidence.map((e) => e.from.key)).size;
  // A service declaration points at all replicas. A label or manual link
  // targeting one container still points at that exact replica after grouping.
  const targetCount =
    evidence[0].to.members?.length ??
    new Set(evidence.map((e) => e.to.key)).size;
  return {
    ...group,
    count,
    targetCount,
    detail: Array.from(
      new Set(evidence.map((e) => e.detail).filter(Boolean))
    ).join(', '),
  };
}

/**
 * Stacks folds Compose replicas before resolving their links. Networks keeps
 * the individual containers, with a service target for a declaration pointing
 * at several replicas. Both retain the original endpoints in the inspector.
 */
export function projectTopology(
  inventories: Inventory[],
  links: LocalLink[],
  mode: 'stacks' | 'networks'
): Topology {
  const graph = resolveInventory(inventories, links);
  const grouped = mode === 'stacks';
  const services = new Map<string, TopologyNode>();
  const nodes: TopologyNode[] = [];
  const groups = new Map<string, Group>();

  function project(node: Resource): TopologyNode {
    return (grouped && node.service && services.get(node.service)) || node;
  }

  function service(address: string, members: Resource[]) {
    const cached = services.get(address);
    if (cached) return cached;
    const node = serviceNode(address, members, !grouped);
    services.set(address, node);
    nodes.push(node);
    return node;
  }

  graph.nodes.forEach((node) => {
    const members = grouped && node.service && graph.services.get(node.service);
    if (members && node.service) service(node.service, members);
    else nodes.push(node);
  });

  function add(edge: Edge) {
    if (edge.from === edge.to) return;
    const from = project(edge.from);
    const to = project(edge.to);
    const { kind, detail, sharedNamespace } = edge;
    // Combine attachments to the same network but retain each IP. Distinct
    // declarations and differently named notes are separate relationships.
    const key = JSON.stringify([
      from.key,
      to.key,
      kind,
      sharedNamespace,
      kind === 'membership' ? '' : detail,
    ]);
    let group = groups.get(key);
    if (!group) {
      group = { from, to, kind, sharedNamespace, evidence: [] };
      groups.set(key, group);
    }
    group.evidence.push({ from: edge.from, to: edge.to, detail });
  }

  graph.edges.forEach(add);
  graph.references.forEach(({ from, address, targets, kind, detail }) => {
    const to = targets.length > 1 ? service(address, targets) : targets[0];
    add({ from, to, kind, detail: detail || address });
  });

  return {
    nodes,
    edges: Array.from(groups.values(), aggregate),
    missing: graph.missing,
  };
}
