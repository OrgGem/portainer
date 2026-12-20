import { X } from 'lucide-react';
import { useMemo, useState } from 'react';
import { v4 as uuid } from 'uuid';

import {
  Cable,
  cableKinds,
  Device,
  deviceKinds,
  DiagramBody,
  DiagramNode,
  Selection,
} from './diagram';
import styles from './InfrastructureInspector.module.css';

export const labels = {
  site: 'Site',
  rack: 'Rack',
  switch: 'Switch',
  router: 'Router',
  server: 'Server',
  external: 'External service',
  vpn: 'VPN',
  host: 'Docker host',
  network: 'Network',
  container: 'Container',
  copper: 'Copper',
  fiber: 'Fiber',
  wireless: 'Wireless',
  logical: 'Logical',
};

interface FormProps {
  body: DiagramBody;
  error?: string;
  onApply(body: DiagramBody, target: Selection): void;
  onCancel(): void;
}

function Actions({
  onCancel,
  error,
  submit,
}: Pick<FormProps, 'onCancel' | 'error'> & { submit: string }) {
  return (
    <div className={styles.footer}>
      {error && (
        <div role="alert" className={styles.notice}>
          {error}
        </div>
      )}
      <div className={styles.actions}>
        <button type="button" onClick={onCancel}>
          Cancel
        </button>
        <button type="submit" className={styles.primary}>
          {submit}
        </button>
      </div>
    </div>
  );
}

function Vlan({
  id,
  value,
  onChange,
  label,
}: {
  value: number;
  onChange(value: number): void;
  label: string;
  id?: string;
}) {
  return (
    <input
      id={id}
      type="number"
      min={1}
      max={4094}
      aria-label={label}
      value={value || ''}
      placeholder="None"
      onChange={(e) => onChange(Number(e.target.value))}
    />
  );
}

function isParent(parent?: Device, kind?: Device['kind']) {
  return (
    kind !== 'site' &&
    (parent?.kind === 'site' || (parent?.kind === 'rack' && kind !== 'rack'))
  );
}

export function DeviceForm({
  body,
  device,
  parent,
  onApply,
  onCancel,
  error,
}: FormProps & {
  device?: Device;
  parent?: Device;
}) {
  const [name, setName] = useState(device?.name || '');
  const [kind, setKind] = useState<Device['kind']>(device?.kind || 'switch');
  const [parentId, setParentId] = useState(
    device?.parentId ?? (parent && isParent(parent) ? parent.id : '')
  );
  const [note, setNote] = useState(device?.note || '');
  const [ports, setPorts] = useState(() =>
    (device?.ports || []).map((p) => ({ ...p, original: p.name }))
  );
  const key = device && `device/${device.id}`;
  const connected = new Set(
    body.links
      .flatMap((l) => [
        l.from === key ? l.fromPort : '',
        l.to === key ? l.toPort : '',
      ])
      .filter(Boolean)
  );
  function addPorts(count: number) {
    const names = new Set(ports.map((p) => p.name.trim()));
    const next = [...ports];
    for (let i = 1; next.length < ports.length + count; i++) {
      if (!names.has(String(i)))
        next.push({ name: String(i), vlan: 0, original: '' });
    }
    setPorts(next);
  }
  function apply() {
    const next: Device = {
      id: device?.id || uuid(),
      name: name.trim(),
      kind,
      parentId,
      note,
      ports: ports.map((p) => ({ name: p.name.trim(), vlan: p.vlan })),
    };
    // Cables refer to ports by name. Update both ends in one undoable change.
    const renamed = new Map(
      ports.filter((p) => p.original).map((p) => [p.original, p.name.trim()])
    );
    const links = device
      ? body.links.map((l) => ({
          ...l,
          fromPort:
            l.from === key
              ? (renamed.get(l.fromPort) ?? l.fromPort)
              : l.fromPort,
          toPort: l.to === key ? (renamed.get(l.toPort) ?? l.toPort) : l.toPort,
        }))
      : body.links;
    onApply(
      {
        ...body,
        links,
        devices: device
          ? body.devices.map((d) => (d.id === device.id ? next : d))
          : [...body.devices, next],
      },
      { node: `device/${next.id}` }
    );
  }
  return (
    <form
      className={styles.editor}
      onSubmit={(e) => {
        e.preventDefault();
        apply();
      }}
    >
      <h4>{device ? 'Edit device' : 'New device'}</h4>
      <label>
        Name
        <input
          required
          maxLength={100}
          value={name}
          placeholder="Core switch"
          onChange={(e) => setName(e.target.value)}
        />
      </label>
      <label>
        Device type
        <select
          value={kind}
          onChange={(e) => {
            const type = e.target.value as Device['kind'];
            if (
              !isParent(
                body.devices.find((d) => d.id === parentId),
                type
              )
            )
              setParentId('');
            setKind(type);
          }}
        >
          {deviceKinds.map((k) => (
            <option key={k} value={k}>
              {labels[k]}
            </option>
          ))}
        </select>
      </label>
      {kind !== 'site' && (
        <label>
          Location
          <select
            value={parentId}
            onChange={(e) => setParentId(e.target.value)}
          >
            <option value="">Top level</option>
            {body.devices
              .filter((d) => d.id !== device?.id && isParent(d, kind))
              .map((d) => (
                <option key={d.id} value={d.id}>
                  {labels[d.kind]} · {d.name}
                </option>
              ))}
          </select>
        </label>
      )}
      <label>
        Notes
        <textarea
          rows={2}
          maxLength={500}
          value={note}
          onChange={(e) => setNote(e.target.value)}
        />
      </label>
      <div className={styles.header}>
        <strong>Ports ({ports.length})</strong>
        <div className={styles.actions}>
          <button
            type="button"
            disabled={ports.length >= 64}
            onClick={() => addPorts(1)}
          >
            Add port
          </button>
          <button
            type="button"
            aria-label="Add 8 ports"
            disabled={ports.length > 56}
            onClick={() => addPorts(8)}
          >
            +8
          </button>
        </div>
      </div>
      {ports.length > 0 && (
        <div className={styles.ports}>
          <span>Port name</span>
          <span>VLAN</span>
        </div>
      )}
      {ports.map((port, i) => (
        <div className={styles.ports} key={i}>
          <input
            aria-label={`Port ${i + 1} name`}
            required
            maxLength={32}
            value={port.name}
            onChange={(e) =>
              setPorts(
                ports.map((p) =>
                  p === port ? { ...p, name: e.target.value } : p
                )
              )
            }
          />
          <Vlan
            label={`Port ${i + 1} VLAN`}
            value={port.vlan}
            onChange={(vlan) =>
              setPorts(ports.map((p) => (p === port ? { ...p, vlan } : p)))
            }
          />
          <button
            type="button"
            aria-label={`Remove port ${i + 1}`}
            disabled={connected.has(port.original)}
            onClick={() => setPorts(ports.filter((p) => p !== port))}
          >
            <X size={14} />
          </button>
        </div>
      ))}
      {connected.size > 0 && (
        <small>Disconnect linked ports before removing them.</small>
      )}
      <Actions
        onCancel={onCancel}
        error={error}
        submit={device ? 'Apply changes' : 'Create device'}
      />
    </form>
  );
}

function physical(kind: Cable['kind']) {
  return kind === 'copper' || kind === 'fiber';
}

export function CableForm({
  body,
  nodes,
  cable,
  source,
  onApply,
  onCancel,
  error,
}: FormProps & {
  nodes: DiagramNode[];
  cable?: Cable;
  source?: DiagramNode;
}) {
  const [draft, setDraft] = useState<Cable>(
    () =>
      cable || {
        id: uuid(),
        kind: 'copper',
        label: '',
        vlan: 0,
        from: source && !source.stale ? source.key : '',
        fromPort: '',
        to: '',
        toPort: '',
      }
  );
  // Keep the full Docker inventory out of label and VLAN keystrokes.
  const options = useMemo(() => {
    function choices(value: string, other: string) {
      return nodes
        .filter((n) => !n.stale || value === n.key)
        .map((n) => (
          <option
            key={n.key}
            value={n.key}
            disabled={n.key === other || n.stale}
          >
            {n.name} · {labels[n.kind]} · {n.stale ? 'Unavailable' : n.subtitle}
          </option>
        ));
    }
    return {
      from: choices(draft.from, draft.to),
      to: choices(draft.to, draft.from),
    };
  }, [nodes, draft.from, draft.to]);

  function apply() {
    const next = { ...draft, label: draft.label.trim() };
    const links = cable
      ? body.links.map((l) => (l.id === cable.id ? next : l))
      : [...body.links, next];
    onApply({ ...body, links }, { cable: draft.id });
  }
  return (
    <form
      className={styles.editor}
      onSubmit={(e) => {
        e.preventDefault();
        apply();
      }}
    >
      <h4>{cable ? 'Edit cable' : 'New cable'}</h4>
      <label>
        Link type
        <select
          value={draft.kind}
          onChange={(e) =>
            setDraft({ ...draft, kind: e.target.value as Cable['kind'] })
          }
        >
          {cableKinds.map((k) => (
            <option key={k} value={k}>
              {labels[k]}
            </option>
          ))}
        </select>
      </label>
      {(['from', 'to'] as const).map((end) => {
        const title = end === 'from' ? 'From' : 'To';
        const port = end === 'from' ? 'fromPort' : 'toPort';
        const selected = nodes.find((n) => n.key === draft[end]);
        const occupied = new Set(
          body.links
            .filter(
              (l) =>
                l.id !== draft.id && physical(draft.kind) && physical(l.kind)
            )
            .flatMap((l) => [
              l.from === draft[end] ? l.fromPort : '',
              l.to === draft[end] ? l.toPort : '',
            ])
        );
        return (
          <div key={end}>
            <label>
              {title}
              <select
                required
                value={draft[end]}
                onChange={(e) =>
                  setDraft({ ...draft, [end]: e.target.value, [port]: '' })
                }
              >
                <option value="">Choose resource</option>
                {options[end]}
              </select>
            </label>
            {!!selected?.device?.ports.length && (
              <label>
                {title} port
                <select
                  value={draft[port]}
                  onChange={(e) =>
                    setDraft({ ...draft, [port]: e.target.value })
                  }
                >
                  <option value="">Unspecified</option>
                  {selected.device.ports.map((p) => (
                    <option
                      key={p.name}
                      value={p.name}
                      disabled={occupied.has(p.name)}
                    >
                      {p.name}
                      {p.vlan ? ` · VLAN ${p.vlan}` : ''}
                      {occupied.has(p.name) ? ' (in use)' : ''}
                    </option>
                  ))}
                </select>
              </label>
            )}
          </div>
        );
      })}
      <label>
        Label
        <input
          maxLength={100}
          value={draft.label}
          placeholder="Uplink"
          onChange={(e) => setDraft({ ...draft, label: e.target.value })}
        />
      </label>
      <label htmlFor="cable-vlan">
        VLAN
        <Vlan
          id="cable-vlan"
          label="VLAN"
          value={draft.vlan}
          onChange={(vlan) => setDraft({ ...draft, vlan })}
        />
      </label>
      <Actions
        onCancel={onCancel}
        error={error}
        submit={cable ? 'Apply changes' : 'Create cable'}
      />
    </form>
  );
}
