import { ComponentProps, useState } from 'react';

import { FilesTable } from '@/react/docker/components/FilesTable';
import { FileData } from '@/react/docker/components/FilesTable/types';
import { useEnvironment } from '@/react/portainer/environments/queries/useEnvironment';
import { EnvironmentType } from '@/react/portainer/environments/types';

import { createPersistedStore } from '@@/datatables/types';
import { useTableState } from '@@/datatables/useTableState';

import { CreateDirectory } from './CreateDirectory';
import { VolumeUpload } from './VolumeUpload';
import { validVolumeName } from './volumePaths';
import { VolumeTextEditor } from './VolumeTextEditor';

const tableKey = 'host-browser';

const settingsStore = createPersistedStore(tableKey, 'Name');

interface Props extends Omit<
  ComponentProps<typeof FilesTable>,
  'writeActions' | 'tableState' | 'title' | 'onEditText'
> {
  isUploadAllowed: boolean;
  relativePath: string;
  endpointId: number;
  volumeId: string;
  nodeName?: string;
  onFileSaved(): void;
}

export function AgentVolumeBrowser({
  relativePath,
  dataset,
  isRoot,
  onBrowse,
  onDelete,
  onDownload,
  onGoToParent,
  onRename,
  isUploadAllowed,
  endpointId,
  volumeId,
  nodeName,
  onFileSaved,
}: Props) {
  const tableState = useTableState(settingsStore, tableKey);
  const environmentQuery = useEnvironment(endpointId);
  const env = environmentQuery.data;
  const type = env?.Type;
  const isLocalUnixDocker =
    type === EnvironmentType.Docker && Boolean(env?.URL?.startsWith('unix://'));
  const canWrite =
    isUploadAllowed &&
    validVolumeName(volumeId) &&
    (type === EnvironmentType.AgentOnDocker ||
      type === EnvironmentType.EdgeAgentOnDocker ||
      isLocalUnixDocker);
  const canEditText =
    canWrite && (type === EnvironmentType.AgentOnDocker || isLocalUnixDocker);
  const [editing, setEditing] = useState<FileData | null>(null);
  const filePath = editing
    ? `${relativePath === '/' ? '' : relativePath}/${editing.Name}`
    : '';

  return (
    <>
      <FilesTable
        tableState={tableState}
        dataset={dataset}
        title={`Volume browser - ${relativePath}`}
        isRoot={isRoot}
        onRename={onRename}
        onBrowse={onBrowse}
        onDownload={onDownload}
        onDelete={onDelete}
        writeActions={
          canWrite && (
            <>
              <CreateDirectory
                key={relativePath}
                endpointId={endpointId}
                volumeId={volumeId}
                relativePath={relativePath}
                nodeName={nodeName}
                onComplete={onFileSaved}
              />
              <VolumeUpload
                endpointId={endpointId}
                volumeId={volumeId}
                relativePath={relativePath}
                nodeName={nodeName}
                onComplete={onFileSaved}
              />
            </>
          )
        }
        onGoToParent={onGoToParent}
        onEditText={canEditText ? setEditing : undefined}
      />
      {editing && (
        <VolumeTextEditor
          key={`${endpointId}:${nodeName}:${volumeId}:${filePath}`}
          target={{ endpointId, volumeId, nodeName, path: filePath }}
          onClose={() => setEditing(null)}
          onSaved={onFileSaved}
        />
      )}
    </>
  );
}
