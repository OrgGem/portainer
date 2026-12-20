import { Upload } from 'lucide-react';
import { ChangeEvent, useEffect, useRef, useState } from 'react';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';
import { notifySuccess } from '@/portainer/services/notifications';
import { withAgentTargetHeader } from '@/react/docker/proxy/queries/utils';

import { Button } from '@@/buttons';
import { Modal } from '@@/modals/Modal';

import { validatePath, validVolumeName, VolumeWriteProps } from './volumePaths';

const maxConcurrentUploads = 3;

export function VolumeUpload({
  endpointId,
  volumeId,
  nodeName,
  relativePath,
  onComplete,
}: VolumeWriteProps) {
  const input = useRef<HTMLInputElement>(null);
  const active = useRef<AbortController>();
  const [progress, setProgress] = useState('');
  const [report, setReport] = useState<{
    total: number;
    destination: string;
    failures: Map<string, string>;
    uploaded: number;
  }>();

  useEffect(() => () => active.current?.abort(), []);

  // The Agent treats an absent volume ID as a host upload.
  if (!validVolumeName(volumeId)) {
    return null;
  }

  return (
    <>
      <input
        ref={input}
        type="file"
        multiple
        className="!hidden"
        aria-label="Choose files to upload"
        data-cy="docker-agent-file-upload-input"
        disabled={!!progress}
        onChange={onSelect}
      />
      <Button
        color="light"
        icon={Upload}
        onClick={() => input.current?.click()}
        disabled={!!progress}
        data-cy="docker-agent-file-upload-button"
      >
        <span aria-live="polite">{progress || 'Upload files'}</span>
      </Button>
      {report && (
        <Modal
          aria-label="Upload results"
          onDismiss={() => setReport(undefined)}
        >
          <Modal.Header title="Upload results" />
          <Modal.Body>
            <p className="break-all">
              Uploaded {report.uploaded} of {report.total} to{' '}
              <code>{report.destination}</code>.
            </p>
            <ul role="alert" className="max-h-64 overflow-auto break-words">
              {Array.from(report.failures, ([name, message]) => (
                <li key={name}>
                  <strong>{name}</strong> — {message}
                </li>
              ))}
            </ul>
          </Modal.Body>
          <Modal.Footer>
            <Button
              data-cy="volume-upload-close"
              onClick={() => setReport(undefined)}
            >
              Close
            </Button>
          </Modal.Footer>
        </Modal>
      )}
    </>
  );

  async function onSelect(event: ChangeEvent<HTMLInputElement>) {
    const field = event.currentTarget;
    const files = Array.from(field.files ?? []);
    field.value = '';
    if (!files.length || active.current) {
      return;
    }

    const controller = new AbortController();
    active.current = controller;
    const counts = new Map<string, number>();
    files.forEach(({ name }) => counts.set(name, (counts.get(name) ?? 0) + 1));
    const failures = new Map<string, string>();
    let uploaded = 0;
    let next = 0;
    let completed = 0;
    setProgress(`Uploading 0 of ${files.length}`);

    // Workers share a queue and the destination captured at selection time.
    async function worker() {
      while (next < files.length && !controller.signal.aborted) {
        const file = files[next++];
        const { name } = file;
        const invalid =
          name.includes('/') || name.includes('\\')
            ? 'Choose a file name without path separators.'
            : validatePath(relativePath, name);
        if (counts.get(name) !== 1) {
          failures.set(name, 'Duplicate file name in this selection.');
        } else if (invalid) {
          failures.set(name, invalid);
        } else {
          try {
            await uploadFile(file, controller.signal);
            uploaded++;
          } catch (error) {
            failures.set(name, parseAxiosError(error, 'Upload failed').message);
          }
        }
        completed++;
        if (!controller.signal.aborted) {
          setProgress(`Uploading ${completed} of ${files.length}`);
        }
      }
    }

    await Promise.all(
      Array.from(
        { length: Math.min(maxConcurrentUploads, files.length) },
        worker
      )
    );
    if (controller.signal.aborted) {
      return;
    }
    active.current = undefined;
    setProgress('');
    if (failures.size) {
      setReport({
        total: files.length,
        destination: relativePath,
        uploaded,
        failures,
      });
    } else {
      notifySuccess(
        'Upload complete',
        `${files.length} file${files.length === 1 ? '' : 's'} uploaded.`
      );
    }
    if (uploaded > 0) {
      onComplete();
    }
  }

  async function uploadFile(file: File, signal: AbortSignal) {
    const body = new FormData();
    body.append('Path', relativePath);
    body.append('file', file);
    await axios.post(`/endpoints/${endpointId}/docker/v2/browse/put`, body, {
      params: { volumeID: volumeId },
      headers: withAgentTargetHeader(nodeName),
      signal,
    });
  }
}
