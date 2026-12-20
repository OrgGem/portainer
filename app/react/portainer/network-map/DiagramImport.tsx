import { Upload, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { DiagramBody } from './diagram';
import { maxDiagramBytes, parseDiagramImport } from './diagramValidation';
import styles from './DiagramImport.module.css';

type Props = {
  environmentIds: number[];
  onImport: (body: DiagramBody) => void;
};

export function DiagramImport({ environmentIds, onImport }: Props) {
  const [open, setOpen] = useState(false);

  return (
    <>
      <button
        type="button"
        aria-haspopup="dialog"
        onClick={() => setOpen(true)}
      >
        <Upload size={15} /> Import
      </button>
      {open && (
        <ImportDialog
          key={environmentIds.join(',')}
          environmentIds={environmentIds}
          onClose={() => setOpen(false)}
          onImport={onImport}
        />
      )}
    </>
  );
}

function ImportDialog({
  environmentIds,
  onClose,
  onImport,
}: Props & { onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const reader = useRef<FileReader>();
  const [preview, setPreview] = useState<DiagramBody>();
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    const element = dialog.current;
    element?.showModal();
    return () => {
      reader.current?.abort();
      element?.close();
    };
  }, []);

  return (
    <dialog
      ref={dialog}
      className={styles.dialog}
      onCancel={onClose}
      aria-label="Import infrastructure"
    >
      <header>
        Import infrastructure
        <button type="button" aria-label="Close import" onClick={onClose}>
          <X size={16} />
        </button>
      </header>
      <p>
        Choose a version 1 JSON file up to 512 KiB. Documented devices, links
        and positions will open in a new private draft for the selected
        environments.
      </p>
      <input
        type="file"
        aria-label="Diagram JSON file"
        accept=".json,application/json"
        disabled={loading}
        onChange={(event) => readFile(event.target.files?.[0])}
      />
      {loading && <p role="status">Reading diagram…</p>}
      {error && <p role="alert">{error}</p>}
      {preview && <Preview body={preview} />}
      <footer>
        <button type="button" onClick={onClose}>
          Cancel
        </button>
        <button
          type="button"
          className={styles.primary}
          disabled={!preview}
          onClick={() => {
            if (preview) {
              onImport(preview);
              onClose();
            }
          }}
        >
          Open private draft
        </button>
      </footer>
    </dialog>
  );

  function readFile(file?: File) {
    setPreview(undefined);
    setError('');
    if (!file) return;
    if (file.size > maxDiagramBytes) {
      setError('Choose a JSON file of up to 512 KiB.');
      return;
    }

    setLoading(true);
    const next = new FileReader();
    reader.current = next;
    next.onerror = () => {
      setError('The selected file could not be read.');
      setLoading(false);
    };
    next.onload = () => {
      try {
        const source = new TextDecoder('utf-8', { fatal: true }).decode(
          next.result as ArrayBuffer
        );
        setPreview(parseDiagramImport(source, environmentIds));
      } catch (err) {
        setError(
          err instanceof TypeError || !(err instanceof Error)
            ? 'Choose a UTF-8 JSON file.'
            : err.message
        );
      } finally {
        setLoading(false);
      }
    };
    next.readAsArrayBuffer(file);
  }
}

function Preview({ body: { name, devices, links } }: { body: DiagramBody }) {
  const names = new Map(
    devices.map((device) => [`device/${device.id}`, device.name])
  );
  return (
    <section aria-label="Import preview">
      <strong>{name}</strong>
      <details open>
        <summary>Devices ({devices.length})</summary>
        <ul>
          {devices.map((device) => (
            <li key={device.id}>
              {device.name} · {device.kind} · {device.ports.length} ports
            </li>
          ))}
        </ul>
      </details>
      <details>
        <summary>Links ({links.length})</summary>
        <ul>
          {links.map((link) => (
            <li key={link.id}>
              {names.get(link.from)} → {names.get(link.to)} · {link.kind}{' '}
              {link.label}
            </li>
          ))}
        </ul>
      </details>
    </section>
  );
}
