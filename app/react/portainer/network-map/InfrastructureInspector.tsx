import { ArrowRight, Pencil, Trash2, X } from 'lucide-react';
import { useEffect, useState } from 'react';

import { Cable, Device, DiagramBody, DiagramNode, Selection } from './diagram';
import { validateDiagram } from './diagramValidation';
import { CableForm, DeviceForm, labels } from './InfrastructureInspectorForms';
import styles from './InfrastructureInspector.module.css';

interface Props {
  body: DiagramBody;
  nodes: DiagramNode[];
  selection?: Selection;
  mode: 'inspect' | 'device' | 'cable';
  readOnly: boolean;
  onSelect(selection?: Selection): void;
  onChange(body: DiagramBody, selection?: Selection): void;
  onMode(mode: Props['mode']): void;
  onEditingChange?(value: boolean): void;
}

export function InfrastructureInspector({
  mode,
  selection,
  readOnly,
  body,
  nodes,
  onChange,
  onMode,
  onEditingChange,
  onSelect,
}: Props) {
  return (
    <aside
      className={styles.inspector}
      aria-label="Infrastructure details"
      key={JSON.stringify([mode, selection, readOnly])}
    >
      <Inspector
        body={body}
        nodes={nodes}
        mode={mode}
        selection={selection}
        readOnly={readOnly}
        onChange={onChange}
        onMode={onMode}
        onEditingChange={onEditingChange}
        onSelect={onSelect}
      />
    </aside>
  );
}

function Inspector({
  body,
  nodes,
  selection,
  mode,
  readOnly,
  onSelect,
  onChange,
  onMode,
  onEditingChange,
}: Props) {
  const [action, setAction] = useState<'edit' | 'delete'>();
  const [error, setError] = useState<string>();
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  const node =
    selection && 'node' in selection ? byKey.get(selection.node) : undefined;
  const device = node?.device;
  const cable =
    selection && 'cable' in selection
      ? body.links.find((l) => l.id === selection.cable)
      : undefined;
  const adjacent = node
    ? body.links.filter((l) => l.from === node.key || l.to === node.key)
    : [];
  const children = device
    ? body.devices.filter((d) => d.parentId === device.id)
    : [];
  const editing = action === 'edit';
  const formOpen =
    !readOnly && (mode !== 'inspect' || (editing && !!(device || cable)));
  useEffect(() => {
    if (!formOpen || !onEditingChange) return undefined;
    onEditingChange(true);
    return () => onEditingChange(false);
  }, [formOpen, onEditingChange]);
  function reset() {
    setError(undefined);
    setAction(undefined);
    onMode('inspect');
  }
  function apply(next: DiagramBody, target?: Selection) {
    const message = validateDiagram(next);
    if (message) {
      setError(message);
      return;
    }
    // Container and network cards disappear with their last cable. Do not
    // retain IDs of removed Docker references in saved coordinates.
    const linked = new Set(next.links.flatMap((l) => [l.from, l.to]));
    const positions = Object.fromEntries(
      Object.entries(next.positions).filter(
        ([key]) =>
          key.startsWith('device/') || key.endsWith('/host') || linked.has(key)
      )
    );
    onChange({ ...next, positions }, target);
    reset();
  }
  function remove() {
    if (cable) {
      apply({ ...body, links: body.links.filter((l) => l.id !== cable.id) });
    } else if (device && node) {
      const positions = { ...body.positions };
      delete positions[node.key];
      apply({
        ...body,
        positions,
        devices: body.devices
          .filter((d) => d.id !== device.id)
          .map((d) =>
            d.parentId === device.id ? { ...d, parentId: device.parentId } : d
          ),
        links: body.links.filter((l) => !adjacent.includes(l)),
      });
    }
  }
  if (!readOnly && (mode === 'device' || (editing && device))) {
    return (
      <DeviceForm
        body={body}
        device={editing ? device : undefined}
        parent={device}
        onApply={apply}
        onCancel={reset}
        error={error}
      />
    );
  }
  if (!readOnly && (mode === 'cable' || (editing && cable))) {
    return (
      <CableForm
        body={body}
        nodes={nodes}
        cable={editing ? cable : undefined}
        source={node}
        onApply={apply}
        onCancel={reset}
        error={error}
      />
    );
  }
  if (!node && !cable) {
    const ports = body.devices.reduce((count, d) => count + d.ports.length, 0);
    const stale = nodes.filter((n) => n.stale);
    return (
      <>
        <h4>Infrastructure</h4>
        <div className={styles.stats}>
          <span>
            <strong>{body.devices.length}</strong> Devices
          </span>
          <span>
            <strong>{ports}</strong> Ports
          </span>
          <span>
            <strong>{body.links.length}</strong> Links
          </span>
        </div>
        <p>Select a device or link to see its details.</p>
        {!readOnly && (
          <p>
            Use <strong>Add device</strong> to document a site, rack or switch.
            Connect its ports to Docker resources with{' '}
            <strong>Add cable</strong>.
          </p>
        )}
        <p className={styles.muted}>
          Documented links describe your infrastructure. Editing the diagram
          leaves Docker configuration unchanged.
        </p>
        {stale.length > 0 && (
          <>
            <h5>Unavailable resources ({stale.length})</h5>
            {stale.map((n) => (
              <button
                key={n.key}
                className={styles.card}
                type="button"
                onClick={() => onSelect({ node: n.key })}
              >
                {n.name}
                <small>{n.subtitle}</small>
              </button>
            ))}
          </>
        )}
      </>
    );
  }
  return (
    <>
      <div className={styles.header}>
        <strong>{node ? labels[node.kind] : 'Link'}</strong>
        <button
          type="button"
          aria-label="Close details"
          onClick={() => onSelect()}
        >
          <X size={15} />
        </button>
      </div>
      {node && (
        <>
          <h4>{node.name}</h4>
          <p className={styles.muted}>{node.subtitle}</p>
          {node.stale && (
            <p className={styles.notice}>
              This resource is unavailable. Refresh its environment or edit a
              link to select a replacement.
            </p>
          )}
          {device?.note && <p className={styles.note}>{device.note}</p>}
        </>
      )}
      {cable && (
        <>
          <h4>{cable.label || labels[cable.kind]}</h4>
          <p className={styles.muted}>{cableCaption(cable)}</p>
          {(['from', 'to'] as const).map((end) => {
            const resource = byKey.get(cable[end]);
            const port = end === 'from' ? cable.fromPort : cable.toPort;
            return (
              <button
                className={styles.card}
                key={end}
                type="button"
                disabled={!resource}
                onClick={() => onSelect({ node: cable[end] })}
              >
                <small>
                  {end === 'from' ? 'From' : 'To'}
                  {port && ` · ${port}`}
                </small>
                {resource?.name || 'Missing resource'}
                <small>
                  {resource?.stale ? 'Unavailable' : resource?.subtitle}
                </small>
              </button>
            );
          })}
        </>
      )}
      {!readOnly &&
        (device || cable) &&
        (action === 'delete' ? (
          <div className={styles.notice}>
            <p>Remove this {device ? 'device' : 'link'} from the diagram?</p>
            {!!adjacent.length && (
              <p>
                This also removes {adjacent.length} connected{' '}
                {adjacent.length === 1 ? 'link' : 'links'}.
              </p>
            )}
            {!!children.length && <p>Child devices will move up one level.</p>}
            {error && <p role="alert">{error}</p>}
            <div className={styles.actions}>
              <button type="button" onClick={reset}>
                Cancel
              </button>
              <button type="button" onClick={remove}>
                Confirm removal
              </button>
            </div>
          </div>
        ) : (
          <div className={styles.actions}>
            <button type="button" onClick={() => setAction('edit')}>
              <Pencil size={14} />
              Edit {device ? 'device' : 'cable'}
            </button>
            <button type="button" onClick={() => setAction('delete')}>
              <Trash2 size={14} />
              Remove
            </button>
          </div>
        ))}
      {device && (device.parentId || !!children.length) && (
        <>
          <h5>Location</h5>
          {[
            ...body.devices.filter((d) => d.id === device.parentId),
            ...children,
          ].map((d) => (
            <button
              key={d.id}
              className={styles.card}
              type="button"
              onClick={() => onSelect({ node: `device/${d.id}` })}
            >
              <small>
                {d.id === device.parentId ? 'Parent' : 'Contains'} ·{' '}
                {labels[d.kind]}
              </small>
              {d.name}
            </button>
          ))}
        </>
      )}
      {node && (
        <>
          <h5>Links ({adjacent.length})</h5>
          {adjacent.map((l) => {
            const outbound = l.from === node.key;
            const other = byKey.get(outbound ? l.to : l.from);
            const port = outbound ? l.fromPort : l.toPort;
            return (
              <button
                key={l.id}
                type="button"
                className={styles.card}
                onClick={() => onSelect({ cable: l.id })}
              >
                {port && (
                  <>
                    {port} <ArrowRight size={13} />{' '}
                  </>
                )}
                {other?.name || 'Missing resource'}
                <small>
                  {[l.label, cableCaption(l)].filter(Boolean).join(' · ')}
                </small>
              </button>
            );
          })}
          {!readOnly && !node.stale && (
            <button type="button" onClick={() => onMode('cable')}>
              Connect resource
            </button>
          )}
        </>
      )}
      {!!device?.ports.length && <PortList device={device} />}
    </>
  );
}

function cableCaption(link: Cable) {
  return [labels[link.kind], link.vlan ? `VLAN ${link.vlan}` : '']
    .filter(Boolean)
    .join(' · ');
}

function PortList({ device }: { device: Device }) {
  return (
    <>
      <h5>Ports ({device.ports.length})</h5>
      {device.ports.map((port) => (
        <div key={port.name} className={styles.header}>
          <span>{port.name}</span>
          <small>{port.vlan ? `VLAN ${port.vlan}` : 'No VLAN'}</small>
        </div>
      ))}
    </>
  );
}
