import { Fragment, useState } from 'react';
import { ArrowUp, ArrowDown, Trash2 } from 'lucide-react';

import { FieldExplorer, useLogSample, SampleTarget } from './FieldExplorer';
import styles from './Logs.module.css';
import {
  Field,
  LogFilter,
  sampleDecision,
  validateFilter,
  Format,
  field,
  metadata,
  preview,
  validate,
} from './format';

export function FieldEditor({
  format,
  context,
  parser,
  templateId,
  target,
  managed,
  changeParser,
  filter,
  change,
}: {
  format: Format;
  context: Record<string, unknown>;
  parser: string;
  templateId?: string;
  target?: SampleTarget;
  managed: boolean;
  changeParser: (next: string) => void;
  filter?: LogFilter;
  change: (f: Format) => void;
}) {
  const [pretty, setPretty] = useState(true);
  const { current, live, controls } = useLogSample(parser, target, templateId);
  const mismatch = current && current.Parser !== parser;
  const sampleError = !current || mismatch;
  const data: Record<string, unknown> = current
    ? live
      ? current.Fields
      : { ...current.Fields, ...context }
    : {};
  const decision = filter ? sampleDecision(filter, data) : true;
  const { Fields: fields, Codec } = format;
  const error = validate(format);
  const result = preview(format, data, pretty, managed);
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
    Object.keys(metadata).find((k) => !fields.some((f) => f.Source === k)) ||
    'message';
  return (
    <>
      <section className={styles.explorer} aria-label="Log field discovery">
        {controls}
        {current &&
          (mismatch ? (
            <div className="space-y-3">
              <p>
                Detected {current.Parser} input. Switch parsers to use its
                fields.
              </p>
              <button
                type="button"
                className="btn btn-default btn-sm"
                onClick={() => changeParser(current.Parser)}
              >
                Use {current.Parser} input
              </button>
            </div>
          ) : current.Parser !== 'text' ? (
            <FieldExplorer
              sample={current}
              fields={fields}
              change={(Fields) => change({ ...format, Fields })}
            />
          ) : (
            <p>
              Plain text provides the message and Docker metadata. Read or paste
              JSON or a Common / Combined access log to discover application
              fields.
            </p>
          ))}
      </section>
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
            {Array.from(
              new Set([...Object.keys(metadata), ...Object.keys(data)])
            ).map((k) => (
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
                          onChange={(e) =>
                            update(i, { Default: e.target.value })
                          }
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
            <code>app.http.status</code> for structured input. Missing or
            invalid values use the default, then{' '}
            {Codec === 'JSONL' ? 'null' : 'an empty cell'}.
          </p>
        </div>
        <div className="min-w-0 space-y-3">
          <div className={styles.preview}>
            <div className="mb-3 flex justify-between">
              <strong>Sample output</strong>
              <span>{Codec}</span>
            </div>
            {filter && !validateFilter(filter) && !sampleError && (
              <p role="status">
                {decision === undefined
                  ? 'Regex evaluated during export · projected output only'
                  : decision
                    ? 'Sample matches filter'
                    : 'Sample excluded by filter'}
              </p>
            )}
            <div className={styles.output} data-cy="log-preview">
              {error || sampleError
                ? 'Check the fields and sample.'
                : decision === false || validateFilter(filter)
                  ? 'No output'
                  : result.output}
            </div>
            {decision !== false &&
              !sampleError &&
              !validateFilter(filter) &&
              Codec !== 'JSONL' &&
              !error && (
                <dl className={styles.columns}>
                  {result.names.map((key, i) => (
                    <Fragment key={key}>
                      <dt>{key}</dt>
                      <dd>{String(result.values[i] ?? '—')}</dd>
                    </Fragment>
                  ))}
                </dl>
              )}
            {decision !== false && !sampleError && !!result.missing && (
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
        </div>
      </div>
    </>
  );
}
