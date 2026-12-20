import { Upload } from 'lucide-react';
import { ComponentProps } from 'react';

import { FilesTable } from '@/react/docker/components/FilesTable';

import { Button } from '@@/buttons';
import { createPersistedStore } from '@@/datatables/types';
import { useTableState } from '@@/datatables/useTableState';

const tableKey = 'host-browser';

const settingsStore = createPersistedStore(tableKey, {
  desc: true,
  id: 'Dir',
});

interface Props extends Omit<
  ComponentProps<typeof FilesTable>,
  'writeActions' | 'tableState' | 'title' | 'onEditText'
> {
  relativePath: string;
  onFileSelectedForUpload(file: File): void;
}

export function AgentHostBrowser({
  relativePath,
  dataset,
  isRoot,
  onBrowse,
  onDelete,
  onDownload,
  onFileSelectedForUpload,
  onGoToParent,
  onRename,
}: Props) {
  const tableState = useTableState(settingsStore, tableKey);

  return (
    <FilesTable
      tableState={tableState}
      dataset={dataset}
      title={`Host browser - ${relativePath}`}
      isRoot={isRoot}
      onRename={onRename}
      onBrowse={onBrowse}
      onDownload={onDownload}
      onDelete={onDelete}
      writeActions={
        <Button
          color="light"
          icon={Upload}
          as="label"
          data-cy="docker-agent-file-upload-button"
        >
          <input
            type="file"
            className="hidden"
            onChange={(e) => {
              const file = e.target.files?.[0];
              if (file) {
                onFileSelectedForUpload(file);
              }
            }}
          />
        </Button>
      }
      onGoToParent={onGoToParent}
    />
  );
}
