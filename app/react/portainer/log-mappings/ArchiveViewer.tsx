import { useEffect, useRef, useState } from 'react';
import { Archive, ArrowLeft, Search } from 'lucide-react';
import { format, startOfToday, subDays, subMinutes } from 'date-fns';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';

import type { ArchiveVersion, Row } from './format';
import { ArchivePage, ArchiveResults } from './ArchiveResults';
import styles from './ArchiveViewer.module.css';

const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
function local(date: Date) {
  return format(date, "yyyy-MM-dd'T'HH:mm:ss");
}
const presets = [
  [15, 'Last 15 minutes'],
  [60, 'Last hour'],
  [360, 'Last 6 hours'],
  [1440, 'Last 24 hours'],
  [0, 'Yesterday'],
] as const;

function interval(minutes: number) {
  const until = minutes ? new Date() : startOfToday();
  return {
    from: local(minutes ? subMinutes(until, minutes) : subDays(until, 1)),
    until: local(until),
  };
}

type Props = {
  row: Row;
  initialContainer: string;
  onClose: () => void;
};

export function ArchiveViewer({ row, initialContainer, onClose }: Props) {
  const [version, setVersion] = useState(row.ArchiveVersions?.[0]?.Version);
  const selected = row.ArchiveVersions?.find((v) => v.Version === version);
  return (
    <div className={styles.viewer}>
      <div className={styles.heading}>
        <button
          type="button"
          className="btn btn-default btn-sm"
          onClick={onClose}
        >
          <ArrowLeft size={14} aria-hidden /> Log mappings
        </button>
        <h3>
          <Archive size={19} aria-hidden />
          {row.Name}
        </h3>
        <span>{row.Environment.Name} · Host archive</span>
        <label>
          Rule version
          <select
            className="form-control"
            value={version}
            onChange={(e) => setVersion(Number(e.target.value))}
          >
            {row.ArchiveVersions?.map((v) => (
              <option key={v.Version} value={v.Version}>
                v{v.Version} · {v.Codec}{' '}
                {v.Version === row.Version ? '(current)' : '(previous)'}
              </option>
            ))}
          </select>
        </label>
      </div>
      {selected && (
        <ArchiveForm
          key={selected.Version}
          row={row}
          version={selected}
          initialContainer={initialContainer}
        />
      )}
    </div>
  );
}

function ArchiveForm({
  row,
  version,
  initialContainer,
}: Pick<Props, 'row' | 'initialContainer'> & { version: ArchiveVersion }) {
  const fields = version.Fields;
  const standalone = row.SourceID.startsWith('container/');
  const replicas = row.Containers.filter(
    (c) => !version.Service || c.Service === version.Service
  );
  const chosen = replicas.find((c) => c.ID === initialContainer);
  const services = Array.from(
    new Set(replicas.map((c) => c.Service).filter(Boolean))
  );
  const [form, setForm] = useState(() => ({
    ...interval(60),
    service:
      version.Service ||
      chosen?.Service ||
      (services.length === 1 ? services[0] : ''),
    container:
      chosen && !standalone && (fields.ContainerID || fields.ContainerName)
        ? chosen.ID
        : '',
    manual: '',
    stream: '',
    search: '',
    limit: 200,
  }));
  // A retained file can name replicas that Docker no longer lists. Keep
  // discovered identities only while viewing the same service and schema.
  const [archived, setArchived] = useState<{ id: string; name: string }[]>([]);
  const [page, setPage] = useState<ArchivePage>();
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const pending = useRef<AbortController>();
  useEffect(() => () => pending.current?.abort(), []);
  const options = replicas.filter((c) => c.Service === form.service);
  const manual = form.container === 'manual';
  const discovered = archived.find(
    (c) => 'archived:' + c.id === form.container
  );
  const replica = options.find((c) => c.ID === form.container);
  const exact = fields.ContainerID;
  const identity = manual
    ? form.manual.trim()
    : discovered?.id || (exact ? replica?.ID : replica?.Name) || '';
  const from = new Date(form.from);
  const until = new Date(form.until);
  const seconds = (until.getTime() - from.getTime()) / 1000;
  function validate() {
    if (!standalone && !form.service.trim())
      return 'Choose a service or enter its archived Compose service name.';
    if (form.container && !identity)
      return 'Choose a container or enter its archived identity.';
    if (exact && identity && !/^[0-9a-f]{64}$/.test(identity))
      return 'Enter the full 64-character Docker container ID.';
    if (!Number.isFinite(seconds) || seconds <= 0 || seconds > 7 * 86400)
      return 'Choose an end after the start, up to 7 days apart.';
    if (new TextEncoder().encode(form.search).length > 256)
      return 'Search text must be at most 256 bytes.';
    return '';
  }
  const validation = validate();
  function update(changes: Partial<typeof form>) {
    setPage(undefined);
    setError('');
    if (changes.service !== undefined) setArchived([]);
    setForm({ ...form, ...changes });
  }
  async function search() {
    if (validation || loading) return;
    const controller = new AbortController();
    pending.current = controller;
    setLoading(true);
    setPage(undefined);
    setError('');
    try {
      const { data } = await axios.post<ArchivePage>(
        '/stacks/log-mappings/archive',
        {
          RuleID: row.ID,
          RuleVersion: version.Version,
          Service: standalone ? '' : form.service.trim(),
          From: from.toISOString(),
          Until: until.toISOString(),
          ContainerID: exact ? identity : '',
          ContainerName: exact ? '' : identity,
          Stream: form.stream,
          Search: form.search,
          Limit: form.limit,
        },
        {
          params: { environmentId: row.Environment.ID },
          signal: controller.signal,
          timeout: 27000,
        }
      );
      if (controller.signal.aborted) return;
      setPage(data);
      if (!standalone && (fields.ContainerName || exact)) {
        const known = new Set(options.map((c) => (exact ? c.ID : c.Name)));
        const old = new Map<string, string>();
        if (discovered) old.set(discovered.id, discovered.name);
        for (const item of data.Entries) {
          const key = exact ? item.ContainerID : item.ContainerName;
          if (key && !known.has(key)) old.set(key, item.ContainerName);
        }
        setArchived(Array.from(old, ([id, name]) => ({ id, name })));
      }
    } catch (err) {
      if (!controller.signal.aborted)
        setError(
          parseAxiosError(err, 'Unable to search archived logs').message
        );
    } finally {
      pending.current = undefined;
      setLoading(false);
    }
  }
  return (
    <>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          search();
        }}
      >
        <fieldset disabled={loading} className={styles.filters}>
          <div className={styles.row}>
            {standalone ? (
              <div className={styles.source}>
                Standalone container
                <strong title={row.SourceID}>
                  {row.Name} · {row.SourceID.slice(10, 22)}
                </strong>
              </div>
            ) : (
              <>
                <label>
                  Service
                  <input
                    list="archive-services"
                    className="form-control"
                    value={form.service}
                    readOnly={!!version.Service}
                    placeholder="Select or type a service"
                    onChange={(e) =>
                      update({
                        service: e.target.value,
                        container: '',
                        manual: '',
                      })
                    }
                  />
                  <datalist id="archive-services">
                    {services.map((service) => (
                      <option key={service} value={service} />
                    ))}
                  </datalist>
                </label>
                {(exact || fields.ContainerName) && (
                  <label>
                    Container
                    <select
                      value={form.container}
                      className="form-control"
                      onChange={(e) =>
                        update({ container: e.target.value, manual: '' })
                      }
                    >
                      <option value="">All containers in service</option>
                      {options.map((c) => (
                        <option key={c.ID} value={c.ID}>
                          {c.Name}
                          {exact ? ' · ' + c.ID.slice(0, 12) : ''}
                        </option>
                      ))}
                      {!!archived.length && (
                        <optgroup label="Found in archived logs">
                          {archived.map(({ id, name }) => (
                            <option key={id} value={'archived:' + id}>
                              {name || id.slice(0, 12)}
                              {name && exact ? ' · ' + id.slice(0, 12) : ''}
                            </option>
                          ))}
                        </optgroup>
                      )}
                      <option value="manual">
                        {exact ? 'Enter archived ID…' : 'Enter archived name…'}
                      </option>
                    </select>
                  </label>
                )}
                {manual && (
                  <label>
                    Archived container {exact ? 'ID' : 'name'}
                    <input
                      className="form-control"
                      placeholder={
                        exact ? 'Full container ID' : 'Exact container name'
                      }
                      value={form.manual}
                      onChange={(e) => update({ manual: e.target.value })}
                    />
                  </label>
                )}
              </>
            )}
            {fields.Stream && (
              <label>
                Stream
                <select
                  className="form-control"
                  value={form.stream}
                  onChange={(e) => update({ stream: e.target.value })}
                >
                  <option value="">All streams</option>
                  <option value="stdout">stdout</option>
                  <option value="stderr">stderr</option>
                  <option value="tty">tty</option>
                </select>
              </label>
            )}
            <label>
              Max lines
              <select
                className="form-control"
                value={form.limit}
                onChange={(e) => update({ limit: Number(e.target.value) })}
              >
                {[50, 100, 200, 500, 1000].map((n) => (
                  <option key={n} value={n}>
                    {n}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <div className={styles.row}>
            <label>
              From
              <input
                type="datetime-local"
                step="1"
                className="form-control"
                value={form.from}
                onChange={(e) => update({ from: e.target.value })}
              />
            </label>
            <label>
              Until (exclusive)
              <input
                type="datetime-local"
                step="1"
                className="form-control"
                value={form.until}
                onChange={(e) => update({ until: e.target.value })}
              />
            </label>
            <div className={styles.ranges}>
              <span>Local time · {timezone} · Up to 7 days</span>
              <div>
                {presets.map(([minutes, label]) => (
                  <button
                    key={label}
                    type="button"
                    className="btn btn-default btn-sm"
                    onClick={() => update(interval(minutes))}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>
          </div>
          <div className={styles.search}>
            <input
              aria-label="Search archived text"
              type="search"
              className="form-control"
              placeholder="Find text in archived lines (case insensitive)"
              autoComplete="off"
              value={form.search}
              onChange={(e) => update({ search: e.target.value })}
            />
            <button
              className="btn btn-primary"
              type="submit"
              disabled={!!validation}
            >
              <Search size={15} aria-hidden /> Search logs
            </button>
          </div>
        </fieldset>
        {loading && (
          <div role="status" className={styles.busy}>
            Reading archive…{' '}
            <button
              type="button"
              className="btn btn-default btn-sm"
              onClick={() => pending.current?.abort()}
            >
              Cancel
            </button>
          </div>
        )}
      </form>
      {(!fields.Time || (!standalone && !exact)) && (
        <div className={styles.notice}>
          {!standalone && !exact && (
            <div>
              {fields.ContainerName
                ? 'This version stores container names only. A reused name may include multiple containers.'
                : 'Service-wide results. This version did not save container IDs or names.'}{' '}
              For exact replica searches, include container_id in future
              exports.
            </div>
          )}
          {!fields.Time && (
            <div>
              No Docker timestamp was saved. Results cover every UTC hour
              overlapping this range.
            </div>
          )}
        </div>
      )}
      {validation && <div role="status">{validation}</div>}
      {error && (
        <div role="alert" className={styles.notice}>
          {error}
        </div>
      )}
      {page ? (
        <ArchiveResults page={page} search={form.search} />
      ) : (
        !loading &&
        !error &&
        !validation && (
          <p className={styles.hint}>
            Select a time range and search to read retained Host files. Leave
            the search box empty to see all matching lines.
          </p>
        )
      )}
    </>
  );
}
