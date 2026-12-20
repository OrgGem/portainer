import type { Cable, DiagramBody, DiagramNode, ExportGraph } from './diagram';
import type { Host, Inventory, LocalLink } from './graph';
import type { Topology } from './topology';
import { layer } from './topologyView';

export function newDiagram(environmentIds: number[]): DiagramBody {
  return {
    version: 1,
    name: 'Untitled diagram',
    environmentIds,
    devices: [],
    links: [],
    positions: {},
  };
}

// A Docker reference is scoped by environment and exact ID. Names, addresses,
// status and all other live details belong to this projection only.
export function diagramGraph(
  body: DiagramBody,
  hosts: Host[],
  inventories: Inventory[]
) {
  const wanted = new Set(body.links.flatMap((l) => [l.from, l.to]));
  const nodes: DiagramNode[] = [];
  const scope = new Set(body.environmentIds);
  const live = new Map(inventories.map((i) => [i.host.Id, i]));
  const parents = new Map(body.devices.map((d) => [d.id, d.name]));
  body.devices.forEach((device) => {
    nodes.push({
      key: `device/${device.id}`,
      name: device.name,
      kind: device.kind,
      subtitle: parents.get(device.parentId) || 'Documented',
      device,
    });
  });
  hosts.forEach((h) => {
    if (!scope.has(h.Id)) return;
    const inventory = live.get(h.Id);
    nodes.push({
      key: `${h.Id}/host`,
      name: h.Name,
      kind: 'host',
      stale: !inventory,
      subtitle: `${h.Type === 2 ? 'Agent' : 'Docker'} · #${h.Id}`,
    });
    inventory?.nodes.forEach((n) => {
      if (n.kind === 'container' || n.kind === 'network')
        nodes.push({
          key: n.key,
          name: n.name,
          kind: n.kind,
          subtitle: `${h.Name} #${h.Id}${n.project ? ` · ${n.project}` : ''}`,
        });
    });
  });
  const available = new Set(nodes.map((n) => n.key));
  wanted.forEach((key) => {
    if (available.has(key)) return;
    const [env, kind, id] = key.split('/');
    if (!scope.has(Number(env)) || (kind !== 'container' && kind !== 'network'))
      return;
    nodes.push({
      key,
      kind,
      name: `Missing ${kind}`,
      subtitle: `#${env} · ${id.slice(0, 12)}`,
      stale: true,
    });
  });
  const visible = nodes.filter(
    (n) => n.device || n.kind === 'host' || wanted.has(n.key)
  );
  const stale = visible.filter((n) => n.stale);
  return { nodes, visible, stale };
}

// Keep existing browser-only links local until explicitly copied into a draft.
export function browserCables(
  links: LocalLink[],
  nodes: DiagramNode[],
  existing: Cable[]
): Cable[] {
  const live = new Set(
    nodes.filter((n) => !n.device && !n.stale).map((n) => n.key)
  );
  const ids = new Set(existing.map((l) => l.id));
  let next = 0;
  return links
    .filter(
      (l) =>
        live.has(l.from) &&
        live.has(l.to) &&
        !existing.some(
          (e) => e.from === l.from && e.to === l.to && e.label === l.label
        )
    )
    .map(({ from, to, label }) => {
      do {
        next += 1;
      } while (ids.has(`manual-${next}`));
      return {
        from,
        to,
        label,
        id: `manual-${next}`,
        fromPort: '',
        toPort: '',
        kind: 'logical',
        vlan: 0,
      };
    });
}

export function filteredExport({
  nodes,
  edges,
}: Pick<Topology, 'nodes' | 'edges'>): ExportGraph {
  return {
    nodes: nodes.map((n) => ({
      key: n.key,
      name: n.name,
      kind: n.members ? 'service' : n.kind,
    })),
    edges: edges.map((e) => ({
      from: e.from.key,
      to: e.to.key,
      kind: layer(e),
      label: '',
    })),
  };
}
