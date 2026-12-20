import { kinds, Resource } from './graph';
import type { TopologyNode, TopologyEdge } from './topology';

export const layers = { ...kinds, namespace: 'Shared namespace' };
export type Layer = keyof typeof layers;

export function layer(edge: TopologyEdge): Layer {
  return edge.sharedNamespace ? 'namespace' : edge.kind;
}

export function stackKey(n: Resource) {
  if (!n.stack || n.oneOff) return undefined;
  return JSON.stringify([n.host.Id, n.project ? 'compose' : 'swarm', n.stack]);
}

export type Scope = 'all' | 'one' | 'two' | 'impact';

// Impact uses incoming, explicitly directed dependencies only. Two containers
// connected to the same bridge are not automatically dependent on one another.
export function neighborhood(
  nodes: TopologyNode[],
  edges: TopologyEdge[],
  root: string,
  scope: Scope
) {
  if (scope === 'all' || !nodes.some((n) => n.key === root))
    return { nodes, edges };
  const next = new Map<string, Set<string>>();
  const selected = new Set([root]);
  function add(from: string, to: string) {
    const targets = next.get(from) || new Set<string>();
    targets.add(to);
    next.set(from, targets);
  }
  const relations =
    scope === 'impact'
      ? edges.filter(
          (e) =>
            e.kind === 'dependency' ||
            e.kind === 'declared' ||
            e.kind === 'traffic'
        )
      : edges;
  relations.forEach(({ from, to }) => {
    add(to.key, from.key);
    if (scope !== 'impact') add(from.key, to.key);
  });
  if (scope === 'impact')
    nodes.forEach((hub) =>
      hub.members?.forEach((member) => add(member.key, hub.key))
    );
  let frontier = [root];
  let depth = scope === 'one' ? 1 : scope === 'two' ? 2 : nodes.length;
  while (frontier.length && depth > 0) {
    const found: string[] = [];
    frontier.forEach((n) =>
      next.get(n)?.forEach((key) => {
        if (!selected.has(key)) {
          selected.add(key);
          found.push(key);
        }
      })
    );
    frontier = found;
    depth -= 1;
  }
  return {
    nodes: nodes.filter((n) => selected.has(n.key)),
    edges: relations.filter(
      (e) => selected.has(e.from.key) && selected.has(e.to.key)
    ),
  };
}

export type VisibleNode = TopologyNode & { folded?: string };

// Collapsing is a presentation operation only. Keep resource IDs, evidence,
// manual annotations and per-replica metadata in the original projection.
export function foldStacks(
  nodes: TopologyNode[],
  edges: TopologyEdge[],
  folded: Set<string>
): { nodes: VisibleNode[]; edges: TopologyEdge[] } {
  if (!folded.size) return { nodes, edges };
  const groups = new Map<string, VisibleNode>();
  const index = new Map<string, VisibleNode>();
  const visible: VisibleNode[] = [];
  nodes.forEach((n) => {
    const key = stackKey(n);
    if (!key || !folded.has(key)) {
      visible.push(n);
      index.set(n.key, n);
      return;
    }
    let group = groups.get(key);
    if (!group) {
      group = {
        key: `stack:${key}`,
        folded: key,
        kind: 'container',
        id: key,
        host: n.host,
        name: n.stack || n.name,
        stack: n.stack,
        summary: '',
        details: [],
        address: '',
        members: [],
      };
      groups.set(key, group);
      visible.push(group);
    }
    group.members?.push(...(n.members || [n]));
    index.set(n.key, group);
  });
  const links = new Map<string, TopologyEdge>();
  edges.forEach((e) => {
    const from = index.get(e.from.key);
    const to = index.get(e.to.key);
    if (!from || !to) return;
    if (!from.folded && !to.folded) {
      links.set(String(links.size), e);
      return;
    }
    if (from === to) return;
    const key = JSON.stringify([from.key, to.key, layer(e)]);
    const old = links.get(key);
    if (old) old.count = (old.count || 1) + (e.count || 1);
    else links.set(key, { ...e, from, to });
  });
  return { nodes: visible, edges: Array.from(links.values()) };
}

// Follow only routes feeding this project and mappings originating in it.
// Never traverse a shared network, listener or destination into other projects.
export function projectLinks(edges: TopologyEdge[], project: string) {
  const selected = new Set(
    edges.filter((e) => e.from.project === project || e.to.project === project)
  );
  const feeders = new Set<string>();
  const pipelines = new Set<string>();
  selected.forEach((e) => {
    if (e.kind === 'traffic' && e.to.project === project)
      feeders.add(e.from.key);
    if (e.kind === 'logs' && e.from.project === project)
      pipelines.add(e.to.key);
  });
  // A rule has at most two upstream levels, listener and gateway container.
  for (let i = 0; i < 2; i += 1) {
    edges.forEach((e) => {
      if (e.kind === 'traffic' && feeders.has(e.to.key)) {
        selected.add(e);
        feeders.add(e.from.key);
      }
    });
  }
  return edges.filter(
    (e) => selected.has(e) || (e.kind === 'logs' && pipelines.has(e.from.key))
  );
}
