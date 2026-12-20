import { useEffect, useMemo, useRef, useState } from 'react';
import { saveAs } from 'file-saver';
import { Download, ShieldCheck, X } from 'lucide-react';

import type { DiagramBody, ExportGraph } from './diagram';
import { buildExport, ExportFormat } from './diagramExportData';
import { maxDiagramBytes } from './diagramValidation';
import styles from './DiagramExport.module.css';

type Props = { graph: ExportGraph; body?: DiagramBody };

const mime = {
  svg: 'image/svg+xml',
  csv: 'text/csv',
  md: 'text/markdown',
  json: 'application/json',
};

export function DiagramExport({ graph, body }: Props) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button
        type="button"
        aria-haspopup="dialog"
        disabled={!graph.nodes.length}
        onClick={() => setOpen(true)}
      >
        <Download size={15} /> Export
      </button>
      {open && (
        <ExportPreview
          graph={graph}
          body={body}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}

function ExportPreview({
  graph,
  body,
  onClose,
}: Props & { onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const image = useRef<HTMLImageElement>(null);
  const large = graph.nodes.length > 256 || graph.edges.length > 500;
  const [chosen, setFormat] = useState<ExportFormat>(large ? 'csv' : 'svg');
  const [named, setNamed] = useState(false);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const format =
    large && (chosen === 'svg' || chosen === 'png') ? 'csv' : chosen;
  const preview = useMemo(
    () => buildExport(format, graph, named, body),
    [format, graph, named, body]
  );
  const visual = format === 'svg' || format === 'png';
  const tooLarge =
    format === 'json' && new Blob([preview.content]).size > maxDiagramBytes;

  useEffect(() => {
    const node = dialog.current;
    node?.showModal();
    return () => node?.close();
  }, []);

  async function download() {
    setBusy(true);
    setError('');
    try {
      const file =
        format === 'png'
          ? await rasterize(image.current)
          : new Blob([preview.content], {
              type: `${mime[format]};charset=utf-8`,
            });
      saveAs(file, `network-map.${format}`);
    } catch {
      setError('Could not generate the file. Try another format.');
    } finally {
      setBusy(false);
    }
  }

  return (
    <dialog
      ref={dialog}
      className={styles.dialog}
      onCancel={onClose}
      aria-label="Export network map"
    >
      <div className={styles.heading}>
        Export network map
        <button type="button" aria-label="Close export" onClick={onClose}>
          <X size={16} />
        </button>
      </div>
      <div className={styles.tools}>
        <label>
          Format
          <select
            value={format}
            onChange={(e) => {
              setFormat(e.target.value as ExportFormat);
              setError('');
            }}
            disabled={busy}
          >
            <option value="svg" disabled={large}>
              SVG diagram
            </option>
            <option value="png" disabled={large}>
              PNG diagram
            </option>
            <option value="csv">CSV inventory</option>
            <option value="md">Markdown inventory</option>
            {body && <option value="json">JSON infrastructure</option>}
          </select>
        </label>
        <label>
          <input
            type="checkbox"
            checked={named}
            disabled={busy}
            onChange={(e) => setNamed(e.target.checked)}
          />
          Include plain display names
        </label>
      </div>
      <div className={styles.notice}>
        <ShieldCheck size={17} />
        <div>
          {named
            ? 'Names can identify your systems. Check the preview before sharing.'
            : 'Aliases replace names and identifiers.'}{' '}
          Notes, addresses, paths and link labels are excluded.
          {format === 'json' &&
            ' Only manual devices and their connections are included. Port names are replaced and VLAN numbers are preserved.'}
          {large &&
            ' Filter to 256 nodes and 500 links or fewer for image export.'}
        </div>
      </div>
      <div className={styles.preview}>
        {visual ? (
          <img
            ref={image}
            alt="Diagram preview"
            src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(preview.content)}`}
          />
        ) : (
          <pre aria-label="File preview">{preview.content}</pre>
        )}
      </div>
      <div className={styles.footer}>
        <span aria-live="polite">
          {preview.nodes} nodes · {preview.edges} links
        </span>
        {!preview.nodes && (
          <span role="alert">No manual devices to export.</span>
        )}
        {tooLarge && (
          <span role="alert">
            Reduce the map to fit the 512 KiB import limit.
          </span>
        )}
        {error && <span role="alert">{error}</span>}
        <button
          type="button"
          onClick={download}
          className={styles.primary}
          disabled={!preview.nodes || busy || tooLarge}
        >
          <Download size={15} /> Download {format.toUpperCase()}
        </button>
      </div>
    </dialog>
  );
}

async function rasterize(image: HTMLImageElement | null) {
  if (!image) throw new Error('Missing preview');
  await image.decode();
  const canvas = document.createElement('canvas');
  canvas.width = image.naturalWidth;
  canvas.height = image.naturalHeight;
  const context = canvas.getContext('2d');
  if (!context) throw new Error('Canvas unavailable');
  context.drawImage(image, 0, 0);
  return new Promise<Blob>((resolve, reject) => {
    canvas.toBlob(
      (file) => (file ? resolve(file) : reject(new Error('Empty PNG'))),
      'image/png'
    );
  });
}
