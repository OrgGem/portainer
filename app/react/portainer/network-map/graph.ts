import type { DockerContainerResponse } from '@/react/docker/containers/types/response';
import type { NetworkListResponseItem } from '@/react/docker/networks/queries/useNetworks';
import type { Environment } from '@/react/portainer/environments/types';

import type { RouteActivity } from './observedProjection';
import { MountInfo, safeMounts } from './storage';

export type ManagedStack = {
  ID: number;
  Name: string;
  CreationDate: number;
  Status: number;
};

export type Host = Pick<Environment, 'Id' | 'Name' | 'Type'>;
export type LocalLink = { from: string; to: string; label: string };
export const linksLabel = 'io.portainer.network-map.links';

export type PortBinding = {
  ip?: string;
  publicPort?: number;
  privatePort: number;
  protocol: string;
};

function formatPort(binding: PortBinding) {
  const container = `${binding.privatePort}/${binding.protocol}`;
  if (!binding.publicPort) return `${container} · unpublished`;
  const ip = binding.ip || '';
  const host = ip.includes(':') ? `[${ip}]` : ip;
  return `${host ? `${host}:` : ''}${binding.publicPort} → ${container}`;
}

export type Resource = {
  key: string;
  id: string;
  host: Host;
  nodeName?: string;
  name: string;
  kind:
    | 'network'
    | 'container'
    | 'volume'
    | 'bind'
    | 'listener'
    | 'route'
    | 'external'
    | 'collector'
    | 'destination';
  managedStack?: ManagedStack;
  mounts?: MountInfo[];
  excludeLogs?: boolean;
  ruleId?: string;
  activity?: RouteActivity;
  summary: string;
  details: string[];
  address: string;
  service?: string;
  project?: string;
  stack?: string;
  serviceName?: string;
  oneOff?: boolean;
  state?: string;
  status?: string;
  image?: string;
  networkMode?: string;
  bindings?: PortBinding[];
  ports?: string[];
  running?: boolean;
  overlay?: boolean;
  driver?: string;
  scope?: string;
  subnets?: string[];
  gateways?: string[];
  internal?: boolean;
  attachable?: boolean;
};

export const kinds = {
  membership: 'Network membership',
  overlay: 'Shared overlay',
  dependency: 'Compose dependency',
  declared: 'Docker label',
  manual: 'Manual link',
  traffic: 'HAProxy route',
  logs: 'Log mapping',
  storage: 'Volume mount',
};

export type Edge = {
  from: Resource;
  to: Resource;
  kind: keyof typeof kinds;
  detail: string;
  sharedNamespace?: boolean;
};

type Reference = {
  from: Resource;
  address: string;
  kind: 'dependency' | 'declared' | 'traffic';
  detail?: string;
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
    const ipam = n.IPAM?.Config || [];
    const subnets = ipam.flatMap((config) => config.Subnet || []);
    const gateways = ipam.flatMap((config) => config.Gateway || []);
    const node: Resource = {
      key: `${host.Id}/network/${n.Id}`,
      id: n.Id,
      host,
      name,
      nodeName: n.Portainer?.Agent?.NodeName,
      kind: 'network',
      driver: n.Driver,
      scope: n.Scope,
      subnets,
      gateways,
      internal: n.Internal,
      attachable: n.Attachable,
      summary: [n.Driver, subnets.join(', ')].filter(Boolean).join(' · '),
      details: [
        n.Scope,
        n.Internal && 'Internal',
        n.Attachable && 'Attachable',
        ...gateways.map((gateway) => `Gateway · ${gateway}`),
      ].filter((s): s is string => !!s),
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
    if (!c.Id || containersById.has(c.Id)) return;
    const labels = c.Labels || {};
    const project = labels['com.docker.compose.project'];
    const service = labels['com.docker.compose.service'];
    const oneOff =
      labels['com.docker.compose.oneoff']?.toLowerCase() === 'true';
    const stack = project || labels['com.docker.stack.namespace'];
    const serviceName = service || labels['com.docker.swarm.service.name'];
    const networkMode = c.HostConfig?.NetworkMode;
    const name = c.Names?.[0]?.replace(/^\//, '') || c.Id.slice(0, 12);
    const bindings = (c.Ports || []).map((p) => ({
      ip: p.IP,
      privatePort: p.PrivatePort,
      publicPort: p.PublicPort,
      protocol: p.Type,
    }));
    const ports = Array.from(new Set(bindings.map(formatPort)));
    const node: Resource = {
      key: `${host.Id}/container/${c.Id}`,
      id: c.Id,
      host,
      name,
      nodeName: c.Portainer?.Agent?.NodeName,
      kind: 'container',
      mounts: safeMounts(c),
      excludeLogs: labels['io.portainer.log-export.exclude'] === 'true',
      project,
      stack,
      serviceName,
      oneOff,
      state: c.State,
      status: c.Status,
      image: c.Image,
      networkMode,
      bindings,
      ports,
      summary: [stack, serviceName || c.State, oneOff && 'One-off']
        .filter(Boolean)
        .join(' · '),
      details: [
        c.Image,
        c.Status || c.State,
        networkMode && `Mode · ${networkMode}`,
        ...ports,
      ].filter((s): s is string => !!s),
      address: `${host.Id}/@container/${name}`,
      service:
        project &&
        service &&
        !oneOff &&
        /^[\w.-]+$/.test(project) &&
        /^[\w.-]+$/.test(service)
          ? `${host.Id}/${project}/${service}`
          : undefined,
      running: c.State === 'running',
    };
    add(node, labels);
    containersById.set(c.Id, node);
    const sameName = containersByName.get(name) || [];
    sameName.push(node);
    containersByName.set(name, sameName);
    if (project && /^[\w.-]+$/.test(project)) {
      const deps = new Set(
        labels['com.docker.compose.depends_on']
          ?.split(',')
          .map((entry) => entry.trim().split(':')[0])
          .filter(Boolean)
      );
      deps.forEach((dep) => {
        if (!/^[\w.-]+$/.test(dep)) {
          missing += 1;
          return;
        }
        references.push({
          from: node,
          address: `${host.Id}/${project}/${dep}`,
          kind: 'dependency',
        });
      });
    }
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
      } else if (
        byContainerName &&
        byContainerName.length > 1 &&
        from.nodeName
      ) {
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
        sharedNamespace: true,
      });
    }
  });

  return { host, nodes, edges, references, missing };
}

// Keep each service's targets in one shared array. Projections can resolve a
// reference to a service directly without first materializing N × M edges.
export function resolveInventory(inventories: Inventory[], links: LocalLink[]) {
  const nodes = inventories.flatMap((i) => i.nodes);
  const edges = inventories.flatMap((i) => i.edges);
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  const byAddress = indexBy(nodes, (n) => n.address);
  const services = indexBy(
    nodes.filter((n) => n.service),
    (n) => n.service || ''
  );
  const references: (Reference & { targets: Resource[] })[] = [];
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
    i.references.forEach(({ from, address, kind, detail }) => {
      const exact = byAddress.get(address);
      const targets = exact?.length === 1 ? exact : services.get(address);
      if (!targets?.length) {
        missing += 1;
        return;
      }
      references.push({ from, kind, address, targets, detail });
    });
  });
  links.forEach((link) => {
    const from = byKey.get(link.from);
    const to = byKey.get(link.to);
    if (from && to && from !== to)
      edges.push({ from, to, kind: 'manual', detail: link.label });
  });
  return { nodes, edges, services, references, missing };
}

export function connect(inventories: Inventory[], links: LocalLink[]) {
  const { nodes, edges, references, missing } = resolveInventory(
    inventories,
    links
  );
  references.forEach(({ from, kind, address, targets, detail }) => {
    targets.forEach((to) => {
      if (from !== to)
        edges.push({ from, to, kind, detail: detail || address });
    });
  });
  return { nodes, edges, missing };
}

export function isCrossHost({ from, to }: Edge) {
  return from.host.Id !== to.host.Id;
}

function matchesResource(n: Resource, term: string) {
  return [n.name, n.host.Name, n.summary, n.nodeName, ...n.details]
    .join(' ')
    .toLowerCase()
    .includes(term);
}

export function filterGraph<
  T extends Resource & { members?: Resource[] },
  E extends Edge,
>(
  graph: { nodes: T[]; edges: E[] },
  search: string,
  cross: boolean,
  showUnused: boolean
) {
  const term = search.trim().toLowerCase();
  const matches = new Set<Resource>(
    graph.nodes.filter(
      (n) =>
        !term ||
        matchesResource(n, term) ||
        n.members?.some((member) => matchesResource(member, term))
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
        (n.kind !== 'network' || showUnused || !!term))
  );
  return { nodes, edges };
}
