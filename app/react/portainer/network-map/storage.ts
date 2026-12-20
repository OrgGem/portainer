import type { DockerContainerResponse } from '@/react/docker/containers/types/response';

import type { Inventory, Resource } from './graph';

export type MountInfo = { target: string; readOnly?: boolean } & (
  | { type: 'bind' }
  | { type: 'volume'; name: string }
);

export type VolumeInfo = {
  Name: string;
  Driver?: string;
  NodeName?: string;
};

// Match the managed container volume exclusions before either query is cached.
// In particular, gateway volume names contain the gateway ownership token.
function visibleVolume(name: unknown): name is string {
  return (
    typeof name === 'string' &&
    /^[a-zA-Z0-9][\w.-]*$/.test(name) &&
    !/^portainer-(traffic|vector)-/.test(name) &&
    name !== 'portainer_data'
  );
}

export function safeVolumeList(data: unknown): VolumeInfo[] {
  const rows =
    data && typeof data === 'object' && 'Volumes' in data ? data.Volumes : data;
  if (!Array.isArray(rows)) return [];
  return rows.flatMap((v) => {
    if (!visibleVolume(v?.Name)) return [];
    const node = v.Portainer?.Agent?.NodeName;
    return [
      {
        Name: v.Name,
        Driver: typeof v.Driver === 'string' ? v.Driver : undefined,
        NodeName: typeof node === 'string' ? node : undefined,
      },
    ];
  });
}

export function safeMounts(
  container: Partial<DockerContainerResponse>
): MountInfo[] {
  if (!Array.isArray(container.Mounts)) return [];
  return container.Mounts.flatMap<MountInfo>((mount) => {
    const target = mount?.Destination;
    if (typeof target !== 'string' || !target) return [];
    const readOnly = typeof mount.RW === 'boolean' ? !mount.RW : undefined;
    if (mount.Type === 'bind') return [{ type: 'bind', target, readOnly }];
    if (mount.Type === 'volume' && visibleVolume(mount.Name)) {
      return [{ type: 'volume', name: mount.Name, target, readOnly }];
    }
    return [];
  });
}

export function addStorage(input: Inventory, volumes: VolumeInfo[]): Inventory {
  const { host } = input;
  const byName = new Map<string, VolumeInfo[]>();
  volumes.forEach((v) => {
    if (!visibleVolume(v.Name)) return;
    const rows = byName.get(v.Name) || [];
    rows.push(v);
    byName.set(v.Name, rows);
  });
  const mounted = new Map<string, Resource>();
  const edges = [...input.edges];

  input.nodes.forEach((from) => {
    if (from.kind !== 'container' || from.host.Id !== host.Id) return;
    const targets = new Set<string>();
    from.mounts?.forEach((mount) => {
      if (targets.has(mount.target)) return;
      const mode =
        mount.readOnly == null
          ? 'Access unknown'
          : mount.readOnly
            ? 'RO'
            : 'RW';
      let to: Resource;
      if (mount.type === 'volume') {
        // Different Agent nodes can each have a local volume with the same
        // name. Never infer a relationship when the node is ambiguous.
        const rows = byName.get(mount.name) || [];
        const matches = from.nodeName
          ? rows.filter((v) => !v.NodeName || v.NodeName === from.nodeName)
          : rows;
        if (matches.length !== 1) return;
        const { Name, Driver, NodeName } = matches[0];
        const nodeName = NodeName || from.nodeName;
        const key = `${host.Id}/volume/${Name}${nodeName ? `/${nodeName}` : ''}`;
        to = mounted.get(key) || {
          key,
          host,
          nodeName,
          kind: 'volume',
          id: Name,
          name: Name,
          driver: Driver,
          summary: Driver ? `Volume · ${Driver}` : 'Volume',
          details: [],
          address: '',
        };
      } else {
        // A bind target belongs to one container. Do not use its host path
        // for identity, labels, tooltips, search, or persisted positions.
        const id = `${from.id}/${mount.target}`;
        to = {
          key: `${host.Id}/bind/${id}`,
          id,
          host,
          kind: 'bind',
          nodeName: from.nodeName,
          name: mount.target,
          summary: `Bind mount · ${mode}`,
          details: [from.name],
          address: '',
        };
      }
      targets.add(mount.target);
      mounted.set(to.key, to);
      edges.push({
        from,
        to,
        kind: 'storage',
        detail: `${mount.target} · ${mode}`,
      });
    });
  });
  return { ...input, nodes: [...input.nodes, ...mounted.values()], edges };
}
