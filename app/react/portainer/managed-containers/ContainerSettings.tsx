import { useState } from 'react';

import type {
  RuntimeoptionsOptions as Settings,
  RuntimeoptionsVariable,
} from '@api/types.gen';

import { useNetworks } from '@/react/docker/networks/queries/useNetworks';
import { useVolumes } from '@/react/docker/volumes/queries/useVolumes';

export type ContainerOptions = Settings;

export function settingsError(options?: Settings) {
  const mounts = options?.Mounts || [];
  const env = options?.Env || [];
  if (
    mounts.some(
      (m) =>
        !m.Source ||
        !m.Target?.startsWith('/') ||
        (m.Type === 'bind' && !m.Source.startsWith('/'))
    )
  )
    return 'Select each volume or enter an absolute host path and an absolute container path.';
  if (
    mounts.some((m, i) =>
      mounts
        .slice(0, i)
        .some(
          (p) =>
            p.Target === m.Target ||
            p.Target?.startsWith(m.Target + '/') ||
            m.Target?.startsWith(p.Target + '/')
        )
    )
  )
    return 'Mount paths in the container cannot overlap.';
  if (env.some((e) => !e.Name || !/^[a-zA-Z_][a-zA-Z0-9_]*$/.test(e.Name)))
    return 'Enter a valid name for every environment variable.';
  if (new Set(env.map((e) => e.Name)).size !== env.length)
    return 'Variable names must be unique.';
  return '';
}

export function SettingsSummary({
  options,
  networkLabel,
}: {
  options?: Settings;
  networkLabel?: string;
}) {
  return (
    <p className="text-sm">
      Network · {networkLabel || options?.Network || 'Docker default'} ·{' '}
      {options?.Mounts?.length || 0} additional mounts ·{' '}
      {options?.Env?.length || 0} environment variables
    </p>
  );
}

export function ContainerSettings({
  environmentId,
  value = {},
  onChange,
  disabled = false,
  disableNetwork = false,
  networkLabel,
  service,
}: {
  environmentId: number;
  value?: Settings;
  onChange: (o: Settings) => void;
  disabled?: boolean;
  disableNetwork?: boolean;
  networkLabel?: string;
  service: 'HAProxy' | 'Vector';
}) {
  const [open, setOpen] = useState(false);
  const error = settingsError(value);
  return (
    <div className="my-3 rounded-lg border border-solid border-gray-4 p-3 th-dark:border-gray-8">
      <button
        type="button"
        className="btn btn-default btn-sm"
        disabled={disabled}
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {open ? 'Hide container settings' : 'Container settings'}
      </button>
      <SettingsSummary options={value} networkLabel={networkLabel} />
      {open && (
        <fieldset className="space-y-3" disabled={disabled}>
          <legend className="sr-only">{service} container settings</legend>
          <p className="text-sm">
            These settings apply to {service} on the selected Docker host.
            Managed mounts
            {service === 'HAProxy' && !disableNetwork
              ? ' and service ingress networks'
              : ''}{' '}
            stay in place.
          </p>
          <ResourceFields
            value={value}
            onChange={onChange}
            environmentId={environmentId}
            disableNetwork={disableNetwork}
          />
          <EnvironmentFields value={value} onChange={onChange} />
        </fieldset>
      )}
      {error && (
        <p role="alert" className="text-danger">
          {error}
        </p>
      )}
    </div>
  );
}

type Fields = { value: Settings; onChange: (o: Settings) => void };
function ResourceFields({
  value,
  onChange,
  environmentId,
  disableNetwork = false,
}: Fields & { environmentId: number; disableNetwork?: boolean }) {
  const networks = useNetworks(environmentId, {});
  const volumes = useVolumes(environmentId);
  const bridges = (networks.data || []).filter(
    (n) =>
      n.Driver === 'bridge' &&
      n.Scope === 'local' &&
      !n.Name.startsWith('portainer-ingress-pt-')
  );
  const names = (volumes.data || [])
    .map((v) => v.Name)
    .filter(
      (n): n is string =>
        !!n && !/^portainer-(traffic|vector)-/.test(n) && n !== 'portainer_data'
    )
    .sort();
  const mounts = value.Mounts || [];
  return (
    <>
      <div className="flex flex-wrap items-end gap-3">
        <label className="flex-1">
          Docker network
          <select
            className="form-control"
            disabled={disableNetwork}
            value={disableNetwork ? '' : value.NetworkID || ''}
            onChange={(e) => {
              const selected = bridges.find((n) => n.Id === e.target.value);
              onChange({
                ...value,
                Network: selected?.Name,
                NetworkID: selected?.Id,
              });
            }}
          >
            <option value="">
              {disableNetwork
                ? 'Host network mode (bridge disabled)'
                : 'Docker default (bridge)'}
            </option>
            {!disableNetwork &&
              value.NetworkID &&
              !bridges.some((n) => n.Id === value.NetworkID) && (
                <option value={value.NetworkID} disabled>
                  {value.Network} (unavailable)
                </option>
              )}
            {bridges.map((n) => (
              <option key={n.Id} value={n.Id}>
                {n.Name}
                {n.Internal ? ' (internal)' : ''}
              </option>
            ))}
          </select>
        </label>
        <button
          type="button"
          className="btn btn-default btn-sm"
          disabled={networks.isFetching || volumes.isFetching}
          onClick={() => {
            networks.refetch();
            volumes.refetch();
          }}
        >
          Refresh resources
        </button>
      </div>
      {(networks.isError || volumes.isError) && (
        <p role="alert">
          Unable to list Docker resources. Check the environment and refresh.
        </p>
      )}
      <div>
        <strong>Additional mounts</strong>
      </div>
      {mounts.map((m, i) => {
        function patch(p: Partial<typeof m>) {
          onChange({
            ...value,
            Mounts: mounts.map((v, j) => (i === j ? { ...v, ...p } : v)),
          });
        }
        return (
          <div key={i} className="flex flex-wrap items-end gap-3">
            <label>
              Mount type
              <select
                className="form-control"
                value={m.Type}
                onChange={(e) => patch({ Type: e.target.value, Source: '' })}
              >
                <option value="volume">Docker volume</option>
                <option value="bind">Host path</option>
              </select>
            </label>
            <label className="min-w-40 flex-1">
              {m.Type === 'volume' ? 'Volume' : 'Host path'}
              {m.Type === 'volume' ? (
                <select
                  className="form-control"
                  value={m.Source || ''}
                  onChange={(e) => patch({ Source: e.target.value })}
                >
                  <option value="">Select a volume</option>
                  {m.Source && !names.includes(m.Source) && (
                    <option disabled value={m.Source}>
                      {m.Source} (unavailable)
                    </option>
                  )}
                  {names.map((n) => (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  ))}
                </select>
              ) : (
                <input
                  className="form-control"
                  placeholder="/srv/shared"
                  value={m.Source || ''}
                  onChange={(e) => patch({ Source: e.target.value })}
                />
              )}
            </label>
            <label className="min-w-40 flex-1">
              Container path
              <input
                className="form-control"
                placeholder="/mnt/shared"
                value={m.Target || ''}
                onChange={(e) => patch({ Target: e.target.value })}
              />
            </label>
            <label>
              <span>
                <input
                  type="checkbox"
                  checked={!!m.ReadOnly}
                  onChange={(e) => patch({ ReadOnly: e.target.checked })}
                />{' '}
                Read-only
              </span>
            </label>
            <button
              className="btn btn-default btn-sm"
              type="button"
              aria-label={'Remove mount ' + (i + 1)}
              onClick={() =>
                onChange({ ...value, Mounts: mounts.filter((_, j) => i !== j) })
              }
            >
              Remove
            </button>
          </div>
        );
      })}
      <button
        type="button"
        className="btn btn-default btn-sm"
        disabled={mounts.length >= 16}
        onClick={() =>
          onChange({
            ...value,
            Mounts: [
              ...mounts,
              { Type: 'volume', Source: '', Target: '', ReadOnly: true },
            ],
          })
        }
      >
        + Add mount
      </button>
    </>
  );
}

function EnvironmentFields({ value, onChange }: Fields) {
  const entries = value.Env || [];
  const [error, showError] = useState('');
  function set(entries: RuntimeoptionsVariable[]) {
    showError('');
    onChange({ ...value, Env: entries });
  }
  async function importFile(file: File) {
    if (file.size > 32768) {
      showError('Select a .env file up to 32 KiB.');
      return;
    }
    try {
      const text = await file.text();
      const lines = text
        .split(/\r?\n/)
        .filter((line) => line.trim() && !line.trimStart().startsWith('#'));
      if (
        entries.length + lines.length > 64 ||
        lines.some((line) => !/^[a-zA-Z_][a-zA-Z0-9_]*=/.test(line))
      ) {
        showError('Use one literal NAME=value per line, up to 64 variables.');
        return;
      }
      set([
        ...entries,
        ...lines.map((line) => ({
          Name: line.slice(0, line.indexOf('=')),
          Value: line.slice(line.indexOf('=') + 1),
        })),
      ]);
    } catch {
      showError('Cannot read this file.');
    }
  }
  return (
    <>
      <div>
        <strong>Environment variables</strong>
      </div>
      <p className="text-sm">
        Values are stored in Portainer and visible in Docker inspect. Avoid
        secrets. Import uses literal NAME=value lines without expansion.
      </p>
      {entries.map((entry, i) => {
        function patch(next: RuntimeoptionsVariable) {
          set(entries.map((v, j) => (i === j ? next : v)));
        }
        return (
          <div key={i} className="flex flex-wrap items-end gap-3">
            <label className="flex-1">
              Variable name
              <input
                className="form-control"
                value={entry.Name || ''}
                disabled={entry.Keep}
                placeholder="TZ"
                onChange={(e) => patch({ ...entry, Name: e.target.value })}
              />
            </label>
            <label className="flex-1">
              Value
              <input
                type="password"
                autoComplete="new-password"
                className="form-control"
                value={entry.Value || ''}
                placeholder={entry.Keep ? 'Saved · type to replace' : 'Value'}
                onChange={(e) =>
                  patch({ Name: entry.Name, Value: e.target.value })
                }
              />
            </label>
            <button
              type="button"
              className="btn btn-default btn-sm"
              aria-label={'Remove variable ' + (i + 1)}
              onClick={() => set(entries.filter((_, j) => i !== j))}
            >
              Remove
            </button>
          </div>
        );
      })}
      <div className="flex flex-wrap items-center gap-3">
        <button
          type="button"
          className="btn btn-default btn-sm"
          disabled={entries.length >= 64}
          onClick={() => set([...entries, { Name: '', Value: '' }])}
        >
          + Add variable
        </button>
        <label>
          Import .env
          <input
            type="file"
            onChange={(e) => {
              const input = e.currentTarget;
              const file = input.files?.[0];
              if (file) importFile(file);
              input.value = '';
            }}
          />
        </label>
      </div>
      {error && <p role="alert">{error}</p>}
    </>
  );
}
