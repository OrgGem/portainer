import type { DockerContainerResponse } from '@/react/docker/containers/types/response';
import type { NetworkListResponseItem } from '@/react/docker/networks/queries/useNetworks';
import type { Environment } from '@/react/portainer/environments/types';

export type Host = Pick<Environment, 'Id' | 'Name' | 'Type'>;
export type LocalLink = { from: string; to: string; label: string };
export const linksLabel = 'io.portainer.network-map.links';

export type Resource = {
  key: string;
  id: string;
  host: Host;
  nodeName?: string;
  name: string;
  kind: 'network' | 'container';
  summary: string;
  details: string[];
  address: string;
  service?: string;
  running?: boolean;
  overlay?: boolean;
};

export const kinds = {
  membership: 'Network membership',
  overlay: 'Shared overlay',
  dependency: 'Compose dependency',
  declared: 'Docker label',
  manual: 'Manual link',
};

export type Edge = {
  from: Resource;
  to: Resource;
  kind: keyof typeof kinds;
  detail: string;
};

type Reference = {
  from: Resource;
  address: string;
  kind: 'dependency' | 'declared';
};

export type Inventory = {
  host: Host;
  nodes: Resource[];
  edges: Edge[];
  references: Reference[];
  missing: number;
};

function indexBy<T>(items: T[], getKey: (item: T) => string) {
  const index = new Map<string, T[]>();
  items.forEach((item) => {
    const key = getKey(item);
    const group = index.get(key) || [];
    group.push(item);
    index.set(key, group);
  });
  return index;
}

// Keep only the fields displayed on the map in the query cache.
export function inventory(
  host: Host,
  networks: NetworkListResponseItem[],
  containers: Partial<DockerContainerResponse>[]
): Inventory {
  const nodes: Resource[] = [];
  const edges: Edge[] = [];
  const references: Reference[] = [];
  let missing = 0;

  function add(node: Resource, labels?: Record<string, string>) {
    nodes.push(node);
    const targets = labels?.[linksLabel]?.split(',').map((raw) => raw.trim());
    new Set(targets).forEach((address) => {
      if (
        /^[1-9]\d*\/(?:@container|@network|[\w.-]+)\/[\w.-]+$/.test(address)
      ) {
        references.push({ from: node, address, kind: 'declared' });
      } else if (address) {
        missing += 1;
      }
    });
  }

  // The Agent can return the same swarm network on multiple nodes.
  const byId = new Map<string, Resource>();
  networks.forEach((n) => {
    if (!n.Id || byId.has(n.Id)) return;
    const name = n.Name || n.Id.slice(0, 12);
    const subnet = n.IPAM?.Config?.map((config) => config.Subnet)
      .filter(Boolean)
      .join(', ');
    const node: Resource = {
      key: `${host.Id}/network/${n.Id}`,
      id: n.Id,
      host,
      name,
      nodeName: n.Portainer?.Agent?.NodeName,
      kind: 'network',
      summary: [n.Driver, subnet].filter(Boolean).join(' · '),
      details: [n.Scope, n.Internal && 'Internal'].filter(
        (s): s is string => !!s
      ),
      address: `${host.Id}/@network/${name}`,
      overlay: n.Driver === 'overlay' && n.Scope === 'swarm',
    };
    byId.set(n.Id, node);
    add(node, n.Labels);
  });
  const byName = indexBy(nodes, (n) => n.name);

  const containersById = new Map<string, Resource>();
  const containersByName = new Map<string, Resource[]>();
  const sharedNamespaces: Array<{ from: Resource; target: string }> = [];

  containers.forEach((c) => {
    if (!c.Id) return;
    const labels = c.Labels || {};
    const project = labels['com.docker.compose.project'];
    const service = labels['com.docker.compose.service'];
    const stack = project || labels['com.docker.stack.namespace'];
    const name = c.Names?.[0]?.replace(/^\//, '') || c.Id.slice(0, 12);
    const ports = new Set(
      c.Ports?.filter((p) => p.PublicPort).map(
        (p) => `${p.PublicPort} → ${p.PrivatePort}/${p.Type}`
      )
    );
    const node: Resource = {
      key: `${host.Id}/container/${c.Id}`,
      id: c.Id,
      host,
      name,
      nodeName: c.Portainer?.Agent?.NodeName,
      kind: 'container',
      summary: [
        stack,
        service || labels['com.docker.swarm.service.name'] || c.State,
      ]
        .filter(Boolean)
        .join(' · '),
      details: [c.Image, c.Status || c.State, ...Array.from(ports)].filter(
        (s): s is string => !!s
      ),
      address: `${host.Id}/@container/${name}`,
      service:
        project && service ? `${host.Id}/${project}/${service}` : undefined,
      running: c.State === 'running',
    };
    add(node, labels);
    containersById.set(c.Id, node);
    const sameName = containersByName.get(name) || [];
    sameName.push(node);
    containersByName.set(name, sameName);
    if (project) {
      const deps = new Set(
        labels['com.docker.compose.depends_on']
          ?.split(',')
          .map((entry) => entry.trim().split(':')[0])
          .filter(Boolean)
      );
      deps.forEach((dep) => {
        references.push({
          from: node,
          address: `${host.Id}/${project}/${dep}`,
          kind: 'dependency',
        });
      });
    }
    const networkMode = c.HostConfig?.NetworkMode;
    if (networkMode?.startsWith('container:')) {
      const target = networkMode.slice('container:'.length).trim();
      if (target) {
        sharedNamespaces.push({ from: node, target });
      }
    }
    Object.entries(c.NetworkSettings?.Networks || {}).forEach(
      ([network, endpoint]) => {
        const candidates = byName.get(network);
        const scoped =
          candidates && candidates.length > 1 && node.nodeName
            ? candidates.filter((n) => n.nodeName === node.nodeName)
            : candidates;
        // Never fall back to a name if Docker provided an unmatched ID.
        const target = endpoint?.NetworkID
          ? byId.get(endpoint.NetworkID)
          : scoped?.length === 1
            ? scoped[0]
            : undefined;
        if (!target) {
          missing += 1;
          return;
        }
        edges.push({
          from: node,
          to: target,
          kind: 'membership',
          detail: [endpoint?.IPAddress, endpoint?.GlobalIPv6Address]
            .filter(Boolean)
            .join(' · '),
        });
      }
    );
  });

  sharedNamespaces.forEach(({ from, target }) => {
    let to = containersById.get(target);
    if (!to) {
      const byContainerName = containersByName.get(target.replace(/^\//, ''));
      if (byContainerName?.length === 1) {
        [to] = byContainerName;
      } else if (byContainerName && byContainerName.length > 1 && from.nodeName) {
        const sameNode = byContainerName.filter(
          (n) => n.nodeName === from.nodeName
        );
        if (sameNode.length === 1) [to] = sameNode;
      }
    }
    if (!to) {
      const prefixMatches = Array.from(containersById.values()).filter((n) =>
        n.id.startsWith(target)
      );
      if (prefixMatches.length === 1) [to] = prefixMatches;
    }
    if (!to) {
      missing += 1;
      return;
    }
    if (to !== from) {
      edges.push({
        from,
        to,
        kind: 'membership',
        detail: 'shared network namespace',
      });
    }
  });

  return { host, nodes, edges, references, missing };
}

export function connect(inventories: Inventory[], links: LocalLink[]) {
  const nodes = inventories.flatMap((i) => i.nodes);
  const edges = inventories.flatMap((i) => i.edges);
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  const byAddress = indexBy(nodes, (n) => n.address);
  const services = indexBy(
    nodes.filter((n) => n.service),
    (n) => n.service || ''
  );
  let missing = inventories.reduce((total, i) => total + i.missing, 0);

  // Use one representative per shared ID to avoid a quadratic mesh.
  const overlays = new Map<string, Resource>();
  nodes
    .filter((n) => n.overlay)
    .forEach((n) => {
      const first = overlays.get(n.id);
      if (!first) overlays.set(n.id, n);
      else if (first.host.Id !== n.host.Id)
        edges.push({ from: first, to: n, kind: 'overlay', detail: n.id });
    });

  inventories.forEach((i) => {
    i.references.forEach(({ from, address, kind }) => {
      const exact = byAddress.get(address);
      const targets = exact?.length === 1 ? exact : services.get(address);
      if (!targets?.length) {
        missing += 1;
        return;
      }
      targets.forEach((to) => {
        if (from !== to) edges.push({ from, to, kind, detail: address });
      });
    });
  });
  links.forEach((link) => {
    const from = byKey.get(link.from);
    const to = byKey.get(link.to);
    if (from && to && from !== to)
      edges.push({ from, to, kind: 'manual', detail: link.label });
  });
  return { nodes, edges, missing };
}

export function isCrossHost({ from, to }: Edge) {
  return from.host.Id !== to.host.Id;
}

export function filterGraph(
  graph: ReturnType<typeof connect>,
  search: string,
  cross: boolean,
  showUnused: boolean
) {
  const term = search.trim().toLowerCase();
  const matches = new Set(
    graph.nodes.filter((n) =>
      [n.name, n.host.Name, n.summary, n.nodeName, ...n.details]
        .join(' ')
        .toLowerCase()
        .includes(term)
    )
  );
  const edges = graph.edges.filter(
    (e) =>
      (!cross || isCrossHost(e)) &&
      (matches.has(e.from) ||
        matches.has(e.to) ||
        e.detail.toLowerCase().includes(term))
  );
  const connected = new Set(edges.flatMap((e) => [e.from, e.to]));
  const nodes = graph.nodes.filter(
    (n) =>
      connected.has(n) ||
      (!cross &&
        matches.has(n) &&
        (n.kind === 'container' || showUnused || !!term))
  );
  return { nodes, edges };
}
