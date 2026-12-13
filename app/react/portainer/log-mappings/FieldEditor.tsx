import { Fragment, useState } from 'react';
import { ArrowUp, ArrowDown, Trash2 } from 'lucide-react';

import styles from './Logs.module.css';
import {
  Field,
  LogFilter,
  sampleDecision,
  validateFilter,
  postgresExample,
  readPostgresSample,
  Format,
  example,
  field,
  readSample,
  metadata,
  preview,
  validate,
} from './format';

export function FieldEditor({
  format,
  context,
  json,
  postgres,
  filter,
  change,
}: {
  format: Format;
  context: Record<string, unknown>;
  json: boolean;
  postgres: boolean;
  filter?: LogFilter;
  change: (f: Format) => void;
}) {
  const [sample, setSample] = useState(postgres ? postgresExample : example);
  const [pretty, setPretty] = useState(true);
  let data = metadata;
  let sampleError = false;
  let notStatement = false;
  if (json) {
    try {
      const parsed = postgres ? readPostgresSample(sample) : readSample(sample);
      notStatement = parsed === null;
      data = parsed || metadata;
    } catch {
      sampleError = true;
    }
  }
  const decision = filter ? sampleDecision(filter, data) : true;
  const { Fields: fields, Codec } = format;
  const error = validate(format);
  const result = preview(format, { ...data, ...context }, pretty);
  function update(i: number, patch: Partial<Field>) {
    change({
      ...format,
      Fields: fields.map((f, index) => (index === i ? { ...f, ...patch } : f)),
    });
  }
  function move(i: number, by: number) {
    const list = fields.slice();
    const [item] = list.splice(i, 1);
    if (by) list.splice(i + by, 0, item);
    change({ ...format, Fields: list });
  }
  const unused =
    Object.keys(data).find((k) => !fields.some((f) => f.Source === k)) ||
    'message';
  return (
    <div className="grid grid-cols-1 gap-5 xl:grid-cols-3">
      <div className="min-w-0 space-y-3 xl:col-span-2">
        <div className="flex items-center justify-between">
          <strong>Output fields · {result.names.length} enabled</strong>
          <button
            type="button"
            className="btn btn-default btn-sm"
            disabled={fields.length >= 64}
            onClick={() =>
              change({
                ...format,
                Fields: [...fields, field(unused, data[unused])],
              })
            }
          >
            Add field
          </button>
        </div>
        <datalist id="filter-source-keys">
          {Object.keys(data)
            .filter((k) => k.startsWith('app.'))
            .map((k) => (
              <option key={k} value={k} />
            ))}
        </datalist>
        <datalist id="log-source-keys">
          {Object.keys(data).map((k) => (
            <option key={k} value={k} />
          ))}
        </datalist>
        <div className="overflow-x-auto">
          <table className="table-hover table" aria-label="Output fields">
            <thead>
              <tr>
                {[
                  'On',
                  'Source',
                  'Output name',
                  'Type',
                  'Default',
                  'Order',
                ].map((k) => (
                  <th key={k}>{k}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {fields.map((f, i) => {
                const row = i + 1;
                return (
                  // Rows are controlled and only their position is stable while typing.

                  <tr key={i}>
                    <td>
                      <input
                        aria-label={`Enable ${row}`}
                        type="checkbox"
                        checked={f.Enabled}
                        onChange={(e) =>
                          update(i, { Enabled: e.target.checked })
                        }
                      />
                    </td>
                    <td>
                      <input
                        className="form-control min-w-[155px]"
                        aria-label={`Source ${row}`}
                        list="log-source-keys"
                        value={f.Source}
                        maxLength={330}
                        onChange={(e) => {
                          const key = e.target.value;
                          const auto = f.Name === field(f.Source).Name;
                          update(i, {
                            Source: key,
                            ...(auto ? { Name: field(key).Name } : {}),
                            ...(key in data
                              ? { Type: field(key, data[key]).Type }
                              : {}),
                          });
                        }}
                      />
                    </td>
                    <td>
                      <input
                        className="form-control min-w-[110px]"
                        maxLength={64}
                        aria-label={`Output name ${row}`}
                        value={f.Name}
                        onChange={(e) => update(i, { Name: e.target.value })}
                      />
                    </td>
                    <td>
                      <select
                        className="form-control min-w-[110px]"
                        aria-label={`Type ${row}`}
                        value={f.Type}
                        onChange={(e) => update(i, { Type: e.target.value })}
                      >
                        {[
                          'string',
                          'integer',
                          'number',
                          'boolean',
                          'timestamp',
                        ].map((t) => (
                          <option key={t}>{t}</option>
                        ))}
                      </select>
                    </td>
                    <td>
                      <input
                        className="form-control min-w-[80px]"
                        maxLength={100}
                        aria-label={`Default ${row}`}
                        value={f.Default}
                        onChange={(e) => update(i, { Default: e.target.value })}
                      />
                    </td>
                    <td>
                      <div className="flex gap-1">
                        {[
                          { label: 'Move up', dir: -1, Icon: ArrowUp },
                          { label: 'Move down', dir: 1, Icon: ArrowDown },
                          { label: 'Remove', dir: 0, Icon: Trash2 },
                        ].map(({ label, dir, Icon }) => (
                          <button
                            key={label}
                            type="button"
                            className={`btn btn-default btn-xs ${styles.action}`}
                            disabled={i + dir < 0 || i + dir >= fields.length}
                            aria-label={`${label} ${row}`}
                            onClick={() => move(i, dir)}
                          >
                            <Icon size={14} />
                          </button>
                        ))}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        {error && (
          <div className="text-danger" role="alert">
            {error}
          </div>
        )}
        <p className="text-muted text-sm">
          Select metadata or enter a nested key such as{' '}
          <code>app.http.status</code> for JSON input. Missing or invalid values
          use the default, then {Codec === 'JSONL' ? 'null' : 'an empty cell'}.
        </p>
      </div>
      <div className="min-w-0 space-y-3">
        <div className={styles.preview}>
          <div className="mb-3 flex justify-between">
            <strong>Sample output</strong>
            <span>{Codec}</span>
          </div>
          {filter &&
            !validateFilter(filter) &&
            !sampleError &&
            !notStatement && (
              <p role="status">
                {decision === undefined
                  ? 'Regex evaluated during export'
                  : decision
                    ? 'Sample matches filter'
                    : 'Sample excluded by filter'}
              </p>
            )}
          <div className={styles.output} data-cy="log-preview">
            {error || sampleError
              ? 'Check the fields and sample.'
              : notStatement
                ? 'No completed PostgreSQL statement or SQL error in this sample.'
                : decision === false || validateFilter(filter)
                  ? 'No output'
                  : result.output}
          </div>
          {decision !== false &&
            !notStatement &&
            !validateFilter(filter) &&
            Codec !== 'JSONL' &&
            !error &&
            !sampleError && (
              <dl className={styles.columns}>
                {result.names.map((key, i) => (
                  <Fragment key={key}>
                    <dt>{key}</dt>
                    <dd>{String(result.values[i] ?? '—')}</dd>
                  </Fragment>
                ))}
              </dl>
            )}
          {decision !== false && !notStatement && !!result.missing && (
            <div className="mt-4 text-xs">
              {result.missing} missing or invalid
            </div>
          )}
        </div>
        {Codec === 'JSONL' ? (
          <label>
            <input
              type="checkbox"
              checked={pretty}
              onChange={(e) => setPretty(e.target.checked)}
            />{' '}
            Indent preview only
          </label>
        ) : (
          <p>Continuous exports omit the header.</p>
        )}
        {json && (
          <details>
            <summary className={styles.toggle}>Sample JSON input</summary>
            <textarea
              className="form-control font-mono"
              aria-label="Sample JSON"
              value={sample}
              rows={9}
              maxLength={8192}
              onChange={(e) => setSample(e.target.value)}
            />
            {sampleError && (
              <div role="alert">
                Enter a JSON object up to five levels deep, without arrays.
              </div>
            )}
            <small>Use mock data. This sample stays in your browser.</small>
          </details>
        )}
      </div>
    </div>
  );
}
