import { FolderPlus } from 'lucide-react';
import { FormEvent, useEffect, useRef, useState } from 'react';
import { isAxiosError } from 'axios';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';
import { notifySuccess } from '@/portainer/services/notifications';
import { withAgentTargetHeader } from '@/react/docker/proxy/queries/utils';

import { Button } from '@@/buttons';
import { Input } from '@@/form-components/Input';
import { Modal } from '@@/modals/Modal';

import { validatePath, VolumeWriteProps } from './volumePaths';

export function CreateDirectory({
  endpointId,
  volumeId,
  relativePath,
  nodeName,
  onComplete,
}: VolumeWriteProps) {
  const [open, setOpen] = useState(false);
  const [path, setPath] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const submittingRef = useRef(false);
  const abortRef = useRef<AbortController | null>(null);
  const validation = validatePath(relativePath, path);

  useEffect(
    () => () => {
      abortRef.current?.abort();
    },
    []
  );

  return (
    <>
      <Button
        color="secondary"
        icon={FolderPlus}
        onClick={() => setOpen(true)}
        data-cy="volume-create-directory"
      >
        Create directory
      </Button>
      {open && (
        <Modal
          aria-label="Create directory"
          onDismiss={busy ? undefined : close}
        >
          <Modal.Header title="Create directory" />
          <form onSubmit={submit}>
            <Modal.Body>
              <p className="mb-3 break-all text-sm">
                Create inside{' '}
                <code>
                  {volumeId}:{relativePath}
                </code>
              </p>
              <label htmlFor="volume-directory-path">Directory path</label>
              <Input
                id="volume-directory-path"
                data-cy="volume-directory-path"
                placeholder="reports/2026/weekly"
                autoComplete="off"
                value={path}
                disabled={busy}
                aria-describedby="volume-directory-hint"
                aria-invalid={!!path && !!validation}
                onChange={(e) => {
                  setPath(e.target.value);
                  setError('');
                }}
              />
              <p id="volume-directory-hint" className="text-muted mt-2 text-sm">
                Use / to create nested directories. Existing directories keep
                their permissions.
              </p>
              {(error || (path && validation)) && (
                <div role="alert" className="text-danger mt-2 break-words">
                  {error || validation}
                </div>
              )}
            </Modal.Body>
            <Modal.Footer>
              <Button
                type="button"
                color="secondary"
                disabled={busy}
                onClick={close}
                data-cy="volume-directory-cancel"
              >
                Cancel
              </Button>
              <Button
                type="submit"
                disabled={busy || !!validation}
                data-cy="volume-directory-submit"
              >
                {busy ? 'Creating…' : 'Create'}
              </Button>
            </Modal.Footer>
          </form>
        </Modal>
      )}
    </>
  );

  function close() {
    setOpen(false);
    setPath('');
    setError('');
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (submittingRef.current || busy || validation) {
      return;
    }
    submittingRef.current = true;
    const controller = new AbortController();
    abortRef.current = controller;
    setBusy(true);
    setError('');
    try {
      await axios.post(
        `/endpoints/${endpointId}/docker/v2/browse/mkdir`,
        undefined,
        {
          params: { volumeID: volumeId, parent: relativePath, path },
          headers: withAgentTargetHeader(nodeName),
          timeout: 30000,
          signal: controller.signal,
        }
      );
      if (controller.signal.aborted) {
        return;
      }
      close();
      notifySuccess('Directory ready', path);
      onComplete();
    } catch (e) {
      if (
        controller.signal.aborted ||
        (isAxiosError(e) && e.code === 'ERR_CANCELED')
      ) {
        return;
      }
      setError(parseAxiosError(e, 'Unable to create directory').message);
    } finally {
      if (abortRef.current === controller) {
        abortRef.current = null;
      }
      submittingRef.current = false;
      if (!controller.signal.aborted) {
        setBusy(false);
      }
    }
  }
}
