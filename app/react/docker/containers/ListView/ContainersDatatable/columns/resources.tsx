import { CellContext } from '@tanstack/react-table';

import { ContainerListViewModel } from '@/react/docker/containers/types';
import { ContainerUsagePanel } from '@/react/docker/components/ResourceUsage/ContainerUsagePanel';

import { useRowContext } from '../RowContext';

import { columnHelper } from './helper';

export const resources = columnHelper.display({
  id: 'resources',
  header: 'CPU / RAM / Storage',
  cell: ResourcesCell,
});

function ResourcesCell({
  row: { original },
}: CellContext<ContainerListViewModel, unknown>) {
  const { environment } = useRowContext();
  if (original.State !== 'running') return null;
  return (
    <ContainerUsagePanel
      key={original.Id}
      environment={environment}
      containerId={original.Id}
    />
  );
}
