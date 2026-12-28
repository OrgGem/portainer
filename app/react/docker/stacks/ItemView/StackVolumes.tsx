import { ColumnDef, RowSelectionState } from '@tanstack/react-table';
import { Database } from 'lucide-react';
import { useMemo, useState } from 'react';

import { hasAuthorizations, useCurrentUser } from '@/react/hooks/useUser';
import {
  Environment,
  EnvironmentType,
} from '@/react/portainer/environments/types';
import { isAgentEnvironment } from '@/react/portainer/environments/utils';

import { Badge } from '@@/Badge';
import { Datatable } from '@@/datatables';
import { useTableStateWithoutStorage } from '@@/datatables/useTableState';
import { Link } from '@@/Link';

import { VolumeLink } from '../../volumes/VolumeLink';

import {
  getStackVolumes,
  StackContainer,
  StackVolume,
} from './getStackVolumes';

interface Props {
  environment: Environment;
  containers?: StackContainer[];
  isError: boolean;
  rowSelection?: RowSelectionState;
  isSwarm?: boolean;
}

const columns: ColumnDef<StackVolume>[] = [
  { accessorKey: 'name', header: 'Name' },
  { accessorKey: 'driver', header: 'Driver' },
  { accessorKey: 'nodeName', header: 'Node' },
  {
    id: 'container',
    header: 'Container',
    accessorFn: (volume) => volume.mounts.map((m) => m.containerName),
    enableSorting: false,
  },
  {
    id: 'path',
    header: 'Path in container',
    accessorFn: (volume) => volume.mounts.map((m) => m.path),
    enableSorting: false,
  },
  {
    id: 'access',
    header: 'Access',
    accessorFn: (volume) => volume.mounts.map((m) => m.access),
    enableSorting: false,
  },
];

const localColumns = columns.filter(
  (column) => !('accessorKey' in column && column.accessorKey === 'nodeName')
);

export function StackVolumes({
  environment,
  containers,
  isError,
  rowSelection,
  isSwarm,
}: Props) {
  const settings = useTableStateWithoutStorage('name');
  const { user, isPureAdmin } = useCurrentUser();
  const isAgent = isAgentEnvironment(environment.Type);
  const isLocalUnixDocker =
    environment.Type === EnvironmentType.Docker &&
    Boolean(environment.URL?.startsWith('unix://'));
  const hasCustomRole =
    user.StandaloneAccessModes?.[environment.Id] === 'enforced';
  const hasStandaloneRole = Boolean(
    user.StandaloneEndpointRoles?.[environment.Id] || hasCustomRole
  );
  const allowsRegularUsers =
    !!environment.SecuritySettings?.allowVolumeBrowserForRegularUsers;
  const canBrowse =
    (isAgent || isLocalUnixDocker) &&
    (isPureAdmin ||
      (hasStandaloneRole
        ? hasAuthorizations(user, 'DockerAgentBrowseList', environment.Id) &&
          // A custom role does not lift the environment setting.
          (!hasCustomRole || allowsRegularUsers)
        : allowsRegularUsers));

  // Picking a container here must never select it for bulk actions. A new
  // checkbox selection in the containers table takes priority over the picker.
  const [override, setOverride] = useState<{
    selection?: RowSelectionState;
    value: string;
  }>();
  const items = useMemo(
    () =>
      [...(containers ?? [])].sort((a, b) =>
        a.Names[0].localeCompare(b.Names[0])
      ),
    [containers]
  );
  const checked = useMemo(
    () => items.filter((c) => rowSelection?.[c.Id]),
    [items, rowSelection]
  );
  const filter =
    override &&
    override.selection === rowSelection &&
    (!override.value || items.some((c) => c.Id === override.value))
      ? override.value
      : selectedFilter(checked);

  const volumes = useMemo(() => {
    if (filter === 'selected') {
      return getStackVolumes(checked);
    }
    return getStackVolumes(
      filter ? items.filter((c) => c.Id === filter) : items
    );
  }, [items, checked, filter]);
  const showNode = items.some((c) => c.NodeName);

  return (
    <Datatable
      title="Related volumes"
      titleIcon={Database}
      description={
        isSwarm && !isAgent
          ? 'Only mounts on the connected Swarm node are visible.'
          : undefined
      }
      data-cy="stack-volumes-datatable"
      settingsManager={settings}
      dataset={volumes}
      columns={showNode ? columns : localColumns}
      disableSelect
      isLoading={!containers && !isError}
      emptyContentLabel={emptyLabel()}
      renderTableActions={() => (
        <label className="mb-0 flex items-center gap-2">
          Container
          <select
            className="form-control input-sm max-w-xs"
            aria-label="Filter volumes by container"
            data-cy="stack-volumes-container-filter"
            disabled={!items.length}
            value={filter}
            onChange={(e) =>
              setOverride({ selection: rowSelection, value: e.target.value })
            }
          >
            <option value="">All containers</option>
            {checked.length > 1 && (
              <option value="selected">
                Selected containers ({checked.length})
              </option>
            )}
            {items.map((c) => (
              <option key={c.Id} value={c.Id}>
                {c.Names[0]}
              </option>
            ))}
          </select>
        </label>
      )}
      renderRow={({ original: volume }) =>
        volume.mounts.map((mount, index) => (
          <tr key={JSON.stringify([mount.containerId, mount.path])}>
            {index === 0 && (
              <>
                <td rowSpan={volume.mounts.length}>
                  <VolumeLink
                    name={volume.name}
                    environmentId={environment.Id}
                    nodeName={volume.nodeName || undefined}
                    isBrowseVisible={canBrowse}
                  />
                </td>
                <td rowSpan={volume.mounts.length}>{volume.driver || '—'}</td>
                {showNode && (
                  <td rowSpan={volume.mounts.length}>
                    {volume.nodeName || '—'}
                  </td>
                )}
              </>
            )}
            <td>
              <Link
                to="docker.containers.container"
                params={{
                  id: mount.containerId,
                  endpointId: environment.Id,
                  nodeName: volume.nodeName || undefined,
                }}
                data-cy={`stack-volume-container-${mount.containerId}`}
              >
                {mount.containerName}
              </Link>
            </td>
            <td>
              <code>{mount.path || '—'}</code>
            </td>
            <td>
              <Badge type={mount.access === 'Read/write' ? 'info' : 'muted'}>
                {mount.access}
              </Badge>
            </td>
          </tr>
        ))
      }
    />
  );

  function emptyLabel() {
    if (isError) {
      return 'Unable to load the stack containers.';
    }
    if (settings.search && volumes.length) {
      return 'No matching volumes.';
    }
    return filter
      ? 'No Docker volumes mounted by the selected containers.'
      : 'No Docker volumes mounted by this stack.';
  }
}

function selectedFilter(checked: StackContainer[]) {
  if (checked.length === 1) {
    return checked[0].Id;
  }
  return checked.length ? 'selected' : '';
}
