import { useMemo, useState } from 'react';

import { logSample } from '@api/sdk.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';

import { Field, Replica, gatewayExample } from './format';
import {
  clientAddress,
  includeFields,
  LogSample,
  parseSamples,
  sampleExample,
  SampleBatch,
} from './samples';
import styles from './Logs.module.css';

export type SampleTarget = {
  environmentId: number;
  sourceId: string;
  replicas: Replica[];
  stream: string;
};

export function useLogSample(
  parser: string,
  target?: SampleTarget,
  templateId?: string,
  prefix = ''
) {
  const [text, setText] = useState<string>();
  const [live, setLive] = useState<SampleBatch>();
  const [selectedContainer, setContainer] = useState('');
  const container = selectedContainer || target?.replicas[0]?.ID || '';
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [index, select] = useState(0);
  const example = text === undefined && !live;
  const input =
    text ??
    (templateId === 'haproxy' && parser === 'json'
      ? gatewayExample
      : sampleExample(parser));
  const parsed = useMemo(() => parseSamples(input, parser), [input, parser]);
  const batch = live ?? parsed;
  const current = batch.Samples[index] ?? batch.Samples[0];

  function reset(value?: string) {
    setText(value);
    select(0);
    setLive(undefined);
    setError('');
  }
  async function read() {
    if (!target || !container || busy) return;
    setContainer(container);
    setBusy(true);
    setError('');
    setText(undefined);
    setLive({ Samples: [], Skipped: 0 });
    select(0);
    try {
      const { data } = await logSample({
        body: {
          SourceID: target.sourceId,
          ContainerID: container,
          Stream: target.stream,
          Parser: parser,
        },
        query: { environmentId: target.environmentId },
        timeout: 10000,
      });
      setLive({
        Samples: (data.Samples ?? []).map(
          ({ Parser, Fields, Limited, Raw }) => ({
            Raw,
            Parser: Parser ?? parser,
            Fields: Fields ?? {},
            Limited: !!Limited,
          })
        ),
        Skipped: data.Skipped ?? 0,
      });
    } catch (err) {
      setError(parseAxiosError(err, 'Cannot load sample').message);
    } finally {
      setBusy(false);
    }
  }

  return {
    current,
    live: !!live,
    controls: (
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <strong>
            {live ? 'Container logs' : example ? 'Example log' : 'Pasted logs'}
          </strong>
          <div className="flex flex-wrap gap-2">
            <button
              className="btn btn-default btn-xs"
              disabled={busy}
              type="button"
              aria-label={prefix + 'Paste logs'}
              onClick={() => reset('')}
            >
              Paste logs
            </button>
            {!example && (
              <button
                className="btn btn-default btn-xs"
                type="button"
                disabled={busy}
                aria-label={prefix + 'Use example'}
                onClick={() => reset()}
              >
                Use example
              </button>
            )}
          </div>
        </div>
        {target && target.replicas.length > 0 && (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <select
                aria-label={prefix + 'Sample container'}
                className="form-control min-w-0 flex-1"
                disabled={busy}
                value={container}
                onChange={(e) => {
                  setContainer(e.target.value);
                  reset();
                }}
              >
                {!target.replicas.some((c) => c.ID === container) && (
                  <option value={container} disabled>
                    Container unavailable
                  </option>
                )}
                {target.replicas.map((c) => (
                  <option key={c.ID} value={c.ID}>
                    {c.Name} · {c.ID.slice(0, 12)}
                  </option>
                ))}
              </select>
              <button
                className="btn btn-primary btn-sm"
                type="button"
                disabled={
                  busy || !target.replicas.some((c) => c.ID === container)
                }
                aria-label={prefix + (busy ? 'Reading…' : 'Read recent logs')}
                onClick={read}
              >
                {busy ? 'Reading…' : 'Read recent logs'}
              </button>
            </div>
            <small>
              Reads up to 20 lines once. Samples may contain private data and
              are never saved to the rule.
            </small>
          </>
        )}
        {!live && (
          <details open={text !== undefined || undefined}>
            <summary className={styles.toggle}>Sample log input</summary>
            <textarea
              className="form-control font-mono"
              aria-label={
                prefix +
                (parser === 'json' || parser === 'postgres'
                  ? 'Sample JSON'
                  : 'Sample logs')
              }
              value={input}
              maxLength={32768}
              rows={6}
              onChange={(e) => reset(e.target.value)}
              placeholder={
                parser === 'text'
                  ? '2026-12-20T08:15:22Z INFO checkout order=842 status=201'
                  : 'Paste a JSON object, JSON lines or access logs'
              }
            />
            <small>
              Pasted logs stay in this browser. Use one event per line or a
              single formatted JSON object.
            </small>
          </details>
        )}
        {parser === 'text' && (
          <small className="block">
            Detect timestamps, log levels, IPv4 addresses and key=value pairs.
            Choose message to keep the full line.
          </small>
        )}
        {live &&
          current?.Parser === 'text' &&
          typeof current.Fields.message === 'string' && (
            <pre className="max-h-32 overflow-auto whitespace-pre-wrap break-all text-xs">
              {current.Fields.message}
            </pre>
          )}
        {error && (
          <div role="alert" className="text-danger">
            {error}
          </div>
        )}
        {!busy && !error && !current && (
          <p role="status">
            {parser === 'postgres'
              ? 'No completed PostgreSQL statements or SQL errors found.'
              : 'No matching sample. Check the input format and stream.'}
          </p>
        )}
        {current && !example && (
          <div className="flex flex-wrap items-center gap-2">
            <label>
              Event{' '}
              <select
                aria-label={prefix + 'Sample event'}
                className="form-control"
                value={batch.Samples[index] ? index : 0}
                onChange={(e) => select(Number(e.target.value))}
              >
                {batch.Samples.map((s, i) => (
                  <option key={i} value={i}>
                    {i + 1} of {batch.Samples.length} ·{' '}
                    {live ? String(s.Fields.timestamp) : s.Parser}
                  </option>
                ))}
              </select>
            </label>
            {current.Limited && (
              <small>
                Some sensitive, oversized or unsupported fields were omitted.
              </small>
            )}
          </div>
        )}
        {batch.Skipped > 0 && (
          <small>
            {batch.Skipped} skipped due to format, eligibility or size limits.
          </small>
        )}
      </div>
    ),
  };
}

export function FieldExplorer({
  sample,
  fields,
  single = false,
  prefix = '',
  disabled,
  change,
}: {
  single?: boolean;
  prefix?: string;
  disabled?: boolean;
  sample: LogSample;
  fields: Field[];
  change: (next: Field[], index?: number) => void;
}) {
  const [search, setSearch] = useState('');
  const query = search.trim().toLowerCase();
  const keys = Object.keys(sample.Fields)
    .filter(
      (k) =>
        k.startsWith('app.') &&
        (k.toLowerCase().includes(query) ||
          (query === 'ip' && clientAddress(k)))
    )
    .sort(
      (a, b) =>
        Number(clientAddress(b)) - Number(clientAddress(a)) ||
        a.localeCompare(b)
    );
  const selected = new Set(
    fields.filter((f) => f.Enabled).map((f) => f.Source)
  );
  const available = keys.filter((k) => !selected.has(k));
  const full =
    fields.length +
      available.filter((k) => !fields.some((f) => f.Source === k)).length >
    64;
  return (
    <div className="min-w-0 space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong>Detected fields · {keys.length}</strong>
        {single ? (
          <small>Choose one field for the .log file</small>
        ) : (
          <button
            type="button"
            className="btn btn-default btn-xs"
            aria-label={prefix + 'Add all shown'}
            disabled={disabled || !available.length || full}
            onClick={() => change(includeFields(fields, available, sample))}
          >
            Add all shown
          </button>
        )}
      </div>
      <input
        className="form-control"
        type="search"
        aria-label={prefix + 'Find detected fields'}
        value={search}
        placeholder="Find fields, e.g. ip or status"
        onChange={(e) => setSearch(e.target.value)}
      />
      <div className={styles.fields}>
        {keys.map((k) => (
          <button
            type="button"
            key={k}
            aria-label={prefix + (single ? 'Use ' : 'Add ') + k}
            disabled={
              disabled ||
              selected.has(k) ||
              (fields.length >= 64 && !fields.some((f) => f.Source === k))
            }
            onClick={() => {
              const next = includeFields(fields, [k], sample);
              change(
                next,
                next.findIndex((f) => f.Source === k)
              );
            }}
          >
            <span>{k}</span>
            <span>{String(sample.Fields[k] ?? 'null').slice(0, 100)}</span>
            <span>
              {selected.has(k)
                ? single
                  ? 'Selected'
                  : 'Added'
                : single
                  ? 'Use'
                  : '+ Add'}
            </span>
          </button>
        ))}
        {!keys.length && <small>No fields found in this event.</small>}
      </div>
      {!single && full && (
        <small>Choose individual fields to stay within 64 rows.</small>
      )}
      {keys.some(clientAddress) && (
        <small>
          Use the client address recorded by your application or trusted proxy.
          Forwarded headers may contain multiple addresses.
        </small>
      )}
    </div>
  );
}
