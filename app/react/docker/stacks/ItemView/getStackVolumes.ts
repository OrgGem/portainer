import { MountPoint } from 'docker-types';

import { ContainerListViewModel } from '@/react/docker/containers/types';

export type StackContainer = Pick<
  ContainerListViewModel,
  'Id' | 'Names' | 'NodeName' | 'Mounts'
>;

export interface StackVolume {
  id: string;
  name: string;
  nodeName: string;
  driver?: string;
  mounts: {
    containerId: string;
    containerName: string;
    path?: string;
    access: string;
  }[];
}

export function getStackVolumes(containers: StackContainer[]) {
  const volumes = new Map<string, StackVolume>();

  containers.forEach((container) => {
    const nodeName = container.NodeName;
    container.Mounts?.forEach((mount) => {
      if (mount.Type !== 'volume' || !mount.Name) {
        return;
      }

      // Local volumes can have the same Docker name on different Swarm nodes.
      const id = JSON.stringify([nodeName, mount.Name]);
      const volume: StackVolume = volumes.get(id) ?? {
        id,
        name: mount.Name,
        driver: mount.Driver,
        nodeName,
        mounts: [],
      };
      volume.mounts.push({
        containerId: container.Id,
        containerName: container.Names[0],
        path: mount.Destination,
        access: mountAccess(mount),
      });
      volumes.set(id, volume);
    });
  });

  return Array.from(volumes.values());
}

function mountAccess(mount: MountPoint) {
  if (typeof mount.RW === 'boolean') {
    return mount.RW ? 'Read/write' : 'Read-only';
  }

  const modes = mount.Mode?.split(',');
  if (modes?.includes('ro')) {
    return 'Read-only';
  }
  return modes?.includes('rw') ? 'Read/write' : '—';
}
