import {
  Fragment,
  KeyboardEvent,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { ArrowUp, ArrowDown, Copy, Trash2 } from 'lucide-react';

import { useCopy } from '@@/buttons/CopyButton/useCopy';

import {
  ElasticContext,
  elasticDocument,
  validateElasticFormat,
} from './elasticDocument';
import { FieldExplorer, useLogSample, SampleTarget } from './FieldExplorer';
import styles from './Logs.module.css';
import {
  Field,
  LogFilter,
  sampleDecision,
  selectLogField,
  validateFilter,
  Format,
  field,
  metadata,
  preview,
  validate,
} from './format';
import { plainSample } from './samples';
import { RawSyntax, parseRawMapping, serializeRawMapping } from './rawConfig';

let nextEditorId = 0;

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
  changeMapping,
  onRawErrorChange,
  resetToken,
  elastic,
  filterSourceId = 'filter-source-keys',
}: {
  elastic?: ElasticContext;
  filterSourceId?: string;
  format: Format;
  context: Record<string, unknown>;
  parser: string;
  templateId?: string;
  target?: SampleTarget;
  managed: boolean;
  changeParser: (next: string) => void;
  filter?: LogFilter;
  change: (f: Format) => void;
  changeMapping?: (f: Format, filter?: LogFilter) => void;
  onRawErrorChange?: (error: string) => void;
  resetToken?: number;
}) {
  const [pretty, setPretty] = useState(true);
  const [mode, setMode] = useState<'visual' | 'raw'>('visual');
  const [syntax, setSyntax] = useState<RawSyntax>('json');
  const [rawText, setRawText] = useState('');
  const [rawError, setRawError] = useState('');
  const [pendingSwitchError, setPendingSwitchError] = useState(false);
  const { handleCopy: handleCopyRaw, copiedSuccessfully: copied } =
    useCopy(rawText);

  const [idPrefix] = useState(() => {
    nextEditorId += 1;
    return `log-field-editor-${nextEditorId}`;
  });
  const sourceListId = `${idPrefix}-sources`;
  const visualTabId = `${idPrefix}-visual-tab`;
  const rawTabId = `${idPrefix}-raw-tab`;
  const rawInputId = `${idPrefix}-raw-input`;
  const rawHelpId = `${idPrefix}-raw-help`;
  const rawErrorId = `${idPrefix}-raw-error`;

  const visualTabRef = useRef<HTMLButtonElement>(null);
  const rawTabRef = useRef<HTMLButtonElement>(null);
  const rawTextareaRef = useRef<HTMLTextAreaElement>(null);
  const lastEmittedRef = useRef('');
  const lastResetRef = useRef(resetToken);

  const activeFilter = filter?.Conditions.length ? filter : undefined;
  const externalSnapshot = useMemo(
    () => JSON.stringify({ format, filter: activeFilter }),
    [format, activeFilter]
  );

  useEffect(() => {
    const resetChanged = resetToken !== lastResetRef.current;
    lastResetRef.current = resetToken;
    if (
      mode === 'raw' &&
      (resetChanged || externalSnapshot !== lastEmittedRef.current)
    ) {
      lastEmittedRef.current = externalSnapshot;
      setRawText(serializeRawMapping(format, activeFilter, syntax));
      setRawError('');
      setPendingSwitchError(false);
      onRawErrorChange?.('');
    }
  }, [
    mode,
    resetToken,
    externalSnapshot,
    format,
    activeFilter,
    syntax,
    onRawErrorChange,
  ]);

  useEffect(() => () => onRawErrorChange?.(''), [onRawErrorChange]);

  const prefix = elastic ? 'Elasticsearch ' : '';
  const { current, live, controls } = useLogSample(
    parser,
    target,
    templateId,
    prefix
  );
  const mismatch = current && current.Parser !== parser;
  const sample = mismatch
    ? parser === 'text' && current.Raw !== undefined
      ? plainSample(current.Raw, current.Fields)
      : undefined
    : current;
  const sampleError = !sample;
  const data: Record<string, unknown> = sample
    ? live
      ? sample.Fields
      : { ...sample.Fields, ...context }
    : {};
  const decision = filter ? sampleDecision(filter, data) : true;
  const { Fields: fields, Codec } = format;
  const error = elastic ? validateElasticFormat(format) : validate(format);
  const result = preview(format, data, pretty, managed);

  function parseMapping(input: string, language: RawSyntax) {
    const parsed = parseRawMapping(input, language);
    if (elastic && parsed.ok) {
      const issue = validateElasticFormat(parsed.format);
      if (issue) return { ok: false as const, error: issue };
    }
    return parsed;
  }

  function applyParsed(nextFormat: Format, nextFilter?: LogFilter) {
    const normalizedFilter = nextFilter?.Conditions.length
      ? nextFilter
      : undefined;
    lastEmittedRef.current = JSON.stringify({
      format: nextFormat,
      filter: normalizedFilter,
    });
    if (changeMapping) {
      changeMapping(nextFormat, normalizedFilter);
    } else {
      change(nextFormat);
    }
  }

  function openRawMode() {
    if (mode === 'raw') return;
    lastEmittedRef.current = externalSnapshot;
    setRawText(serializeRawMapping(format, activeFilter, syntax));
    setRawError('');
    setPendingSwitchError(false);
    onRawErrorChange?.('');
    setMode('raw');
  }

  function openVisualMode() {
    if (mode === 'visual') return;
    if (rawError) {
      setPendingSwitchError(true);
      rawTextareaRef.current?.focus();
      return;
    }
    setPendingSwitchError(false);
    setMode('visual');
  }

  function discardRawAndSwitch() {
    setRawError('');
    setPendingSwitchError(false);
    onRawErrorChange?.('');
    setMode('visual');
  }

  function handleTabKeyDown(e: KeyboardEvent<HTMLButtonElement>) {
    if (
      e.key === 'ArrowRight' ||
      e.key === 'ArrowLeft' ||
      e.key === 'Home' ||
      e.key === 'End'
    ) {
      e.preventDefault();
      const targetRef =
        e.key === 'Home'
          ? visualTabRef
          : e.key === 'End'
            ? rawTabRef
            : e.currentTarget === visualTabRef.current
              ? rawTabRef
              : visualTabRef;
      targetRef.current?.focus();
    }
  }

  function handleRawChange(nextText: string) {
    setRawText(nextText);
    const parsed = parseMapping(nextText, syntax);
    if (parsed.ok) {
      setRawError('');
      setPendingSwitchError(false);
      onRawErrorChange?.('');
      applyParsed(parsed.format, parsed.filter);
    } else {
      setRawError(parsed.error);
      onRawErrorChange?.(parsed.error);
    }
  }

  function handleSyntaxChange(nextSyntax: RawSyntax) {
    if (nextSyntax === syntax) return;
    setSyntax(nextSyntax);
    if (!rawError) {
      setRawText(serializeRawMapping(format, activeFilter, nextSyntax));
      return;
    }
    const recheck = parseMapping(rawText, nextSyntax);
    if (recheck.ok) {
      setRawError('');
      setPendingSwitchError(false);
      onRawErrorChange?.('');
      applyParsed(recheck.format, recheck.filter);
    } else {
      setRawError(recheck.error);
      onRawErrorChange?.(recheck.error);
    }
  }

  function handleFormatRaw() {
    const parsed = parseMapping(rawText, syntax);
    if (!parsed.ok) {
      setRawError(parsed.error);
      onRawErrorChange?.(parsed.error);
      return;
    }
    setRawError('');
    setPendingSwitchError(false);
    onRawErrorChange?.('');
    applyParsed(parsed.format, parsed.filter);
    setRawText(serializeRawMapping(parsed.format, parsed.filter, syntax));
  }
  function update(i: number, patch: Partial<Field>) {
    change({
      ...format,
      Fields: fields.map((f, index) => (index === i ? { ...f, ...patch } : f)),
    });
  }
  function changeFields(Fields: Field[], index?: number) {
    const next = { ...format, Fields };
    change(
      Codec === 'LOG' && index !== undefined
        ? selectLogField(next, index)
        : next
    );
  }
  function move(i: number, by: number) {
    const list = fields.slice();
    const [item] = list.splice(i, 1);
    if (by) list.splice(i + by, 0, item);
    changeFields(
      list,
      list.length && !list.some((f) => f.Enabled) ? 0 : undefined
    );
  }
  const unused =
    Object.keys(metadata).find((k) => !fields.some((f) => f.Source === k)) ||
    'message';
  return (
    <>
      <section
        className={styles.explorer}
        aria-label={
          elastic ? 'Elasticsearch field discovery' : 'Log field discovery'
        }
      >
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
                aria-label={prefix + 'Use ' + current.Parser + ' input'}
                onClick={() => changeParser(current.Parser)}
              >
                Use {current.Parser} input
              </button>
            </div>
          ) : current.Parser === 'text' &&
            !Object.keys(current.Fields).some((key) =>
              key.startsWith('app.')
            ) ? (
            <p>
              No structured fields detected. Use <code>message</code> for the
              original line or choose Docker metadata.
            </p>
          ) : (
            <FieldExplorer
              sample={current}
              prefix={prefix}
              fields={fields}
              single={Codec === 'LOG'}
              disabled={!!rawError}
              change={changeFields}
            />
          ))}
      </section>
      <div className="grid grid-cols-1 gap-5 xl:grid-cols-3">
        <div className="min-w-0 space-y-3 xl:col-span-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-4">
              <strong>Output fields · {result.names.length} enabled</strong>
              <div
                role="tablist"
                aria-label={
                  elastic ? 'Elasticsearch mapping mode' : 'Field mapping mode'
                }
                className={styles.modeTabs}
              >
                <button
                  ref={visualTabRef}
                  aria-label={prefix + 'Visual'}
                  id={visualTabId}
                  type="button"
                  role="tab"
                  aria-selected={mode === 'visual'}
                  tabIndex={mode === 'visual' ? 0 : -1}
                  className={styles.modeTab}
                  onClick={openVisualMode}
                  onKeyDown={handleTabKeyDown}
                >
                  Visual
                </button>
                <button
                  ref={rawTabRef}
                  aria-label={prefix + 'Raw config'}
                  id={rawTabId}
                  type="button"
                  role="tab"
                  aria-selected={mode === 'raw'}
                  tabIndex={mode === 'raw' ? 0 : -1}
                  className={styles.modeTab}
                  onClick={openRawMode}
                  onKeyDown={handleTabKeyDown}
                >
                  Raw config
                </button>
              </div>
            </div>
            {mode === 'visual' ? (
              <button
                type="button"
                className="btn btn-default btn-sm"
                aria-label={prefix + 'Add field'}
                disabled={fields.length >= 64}
                onClick={() =>
                  changeFields(
                    [...fields, field(unused, data[unused])],
                    fields.length
                  )
                }
              >
                Add field
              </button>
            ) : (
              <div className="flex flex-wrap items-center gap-2">
                <div
                  className="btn-group btn-group-xs"
                  role="group"
                  aria-label={prefix + 'Raw syntax'}
                >
                  <button
                    type="button"
                    className={`btn ${syntax === 'json' ? 'btn-primary' : 'btn-default'}`}
                    aria-pressed={syntax === 'json'}
                    onClick={() => handleSyntaxChange('json')}
                  >
                    JSON
                  </button>
                  <button
                    type="button"
                    className={`btn ${syntax === 'yaml' ? 'btn-primary' : 'btn-default'}`}
                    aria-pressed={syntax === 'yaml'}
                    onClick={() => handleSyntaxChange('yaml')}
                  >
                    YAML
                  </button>
                </div>
                <button
                  type="button"
                  className="btn btn-default btn-xs"
                  disabled={!!rawError}
                  onClick={handleFormatRaw}
                >
                  Format
                </button>
                <button
                  type="button"
                  className="btn btn-default btn-xs inline-flex items-center gap-1"
                  onClick={handleCopyRaw}
                >
                  <Copy size={12} aria-hidden="true" />
                  {copied ? 'Copied' : 'Copy'}
                </button>
              </div>
            )}
          </div>
          <datalist id={filterSourceId}>
            {Object.keys(data)
              .filter((k) => k.startsWith('app.'))
              .map((k) => (
                <option key={k} value={k} />
              ))}
          </datalist>
          <datalist id={sourceListId}>
            {Array.from(
              new Set([...Object.keys(metadata), ...Object.keys(data)])
            ).map((k) => (
              <option key={k} value={k} />
            ))}
          </datalist>
          {mode === 'visual' ? (
            <div
              role="tabpanel"
              aria-labelledby={visualTabId}
              className="space-y-3"
            >
              <div className="overflow-x-auto">
                <table
                  className="table-hover table"
                  aria-label={
                    elastic ? 'Elasticsearch output fields' : 'Output fields'
                  }
                >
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
                              aria-label={`${prefix}Enable ${row}`}
                              type={Codec === 'LOG' ? 'radio' : 'checkbox'}
                              name={
                                Codec === 'LOG'
                                  ? idPrefix + '-source'
                                  : undefined
                              }
                              checked={f.Enabled}
                              onChange={(e) =>
                                Codec === 'LOG'
                                  ? change(selectLogField(format, i))
                                  : update(i, { Enabled: e.target.checked })
                              }
                            />
                          </td>
                          <td>
                            <input
                              className="form-control min-w-[155px]"
                              aria-label={`${prefix}Source ${row}`}
                              list={sourceListId}
                              value={f.Source}
                              maxLength={330}
                              onChange={(e) => {
                                const key = e.target.value;
                                const auto = f.Name === field(f.Source).Name;
                                update(i, {
                                  Source: key,
                                  ...(auto ? { Name: field(key).Name } : {}),
                                  ...(Codec !== 'LOG' && key in data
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
                              aria-label={`${prefix}Output name ${row}`}
                              value={f.Name}
                              onChange={(e) =>
                                update(i, { Name: e.target.value })
                              }
                            />
                          </td>
                          <td>
                            <select
                              className="form-control min-w-[110px]"
                              aria-label={`${prefix}Type ${row}`}
                              disabled={Codec === 'LOG'}
                              value={f.Type}
                              onChange={(e) =>
                                update(i, { Type: e.target.value })
                              }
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
                              maxLength={256}
                              aria-label={`${prefix}Default ${row}`}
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
                                  disabled={
                                    i + dir < 0 ||
                                    i + dir >= fields.length ||
                                    (Codec === 'LOG' && fields.length === 1)
                                  }
                                  aria-label={`${prefix}${label} ${row}`}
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
                {Codec === 'LOG' ? (
                  <>
                    Select one source. Only its value is written to the file.
                    Use <code>message</code> for the entire text line.
                  </>
                ) : (
                  <>
                    Select metadata or enter a field such as{' '}
                    <code>
                      {parser === 'text' ? 'app.status' : 'app.http.status'}
                    </code>
                    . Missing or invalid values use the default, then{' '}
                    {Codec === 'JSONL' ? 'null' : 'an empty cell'}.
                  </>
                )}
              </p>
            </div>
          ) : (
            <div
              role="tabpanel"
              aria-labelledby={rawTabId}
              className="space-y-3"
            >
              <div className="space-y-1">
                <label htmlFor={rawInputId}>
                  {prefix}Raw mapping config ({syntax.toUpperCase()})
                </label>
                <textarea
                  ref={rawTextareaRef}
                  id={rawInputId}
                  className={`form-control ${styles.rawTextarea}`}
                  value={rawText}
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  aria-invalid={rawError ? 'true' : 'false'}
                  aria-describedby={
                    rawError ? `${rawHelpId} ${rawErrorId}` : rawHelpId
                  }
                  onChange={(e) => handleRawChange(e.target.value)}
                />
              </div>
              {rawError && (
                <div
                  id={rawErrorId}
                  className="text-danger space-y-2"
                  role="alert"
                >
                  <div>{rawError}</div>
                  {pendingSwitchError && (
                    <div className="flex flex-wrap items-center gap-2">
                      <span>
                        Fix the error above or discard unsynced raw edits to
                        return to Visual mode.
                      </span>
                      <button
                        type="button"
                        className="btn btn-default btn-xs"
                        onClick={discardRawAndSwitch}
                      >
                        Discard raw edits
                      </button>
                    </div>
                  )}
                </div>
              )}
              <p id={rawHelpId} className="text-muted text-sm">
                {elastic ? (
                  <>
                    Keep <code>Codec</code> set to JSONL. Edit{' '}
                  </>
                ) : (
                  <>
                    Edit <code>Codec</code>, <code>Separator</code>,{' '}
                  </>
                )}
                <code>Fields</code>, and optional <code>Filter</code> in{' '}
                {syntax.toUpperCase()}. Valid changes sync immediately with
                Visual mode, filters, and the sample preview.
              </p>
            </div>
          )}
        </div>
        <div className="min-w-0 space-y-3">
          <div className={styles.preview}>
            <div className="mb-3 flex justify-between">
              <strong>
                {elastic ? 'Elasticsearch document preview' : 'Sample output'}
              </strong>
              <span>{Codec}</span>
            </div>
            {filter && !validateFilter(filter) && !sampleError && !rawError && (
              <p role="status">
                {decision === undefined
                  ? 'Regex evaluated during export · projected output only'
                  : decision
                    ? 'Sample matches filter'
                    : 'Sample excluded by filter'}
              </p>
            )}
            <div
              className={styles.output}
              data-cy={elastic ? 'elasticsearch-preview' : 'log-preview'}
            >
              {rawError
                ? 'Fix the raw config to preview output.'
                : error || sampleError
                  ? 'Check the fields and sample.'
                  : decision === false || validateFilter(filter)
                    ? 'No output'
                    : elastic
                      ? elasticDocument(elastic, data, result, pretty)
                      : result.output}
            </div>
            {!rawError &&
              decision !== false &&
              !sampleError &&
              !validateFilter(filter) &&
              Codec !== 'JSONL' &&
              Codec !== 'LOG' &&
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
            {!rawError &&
              decision !== false &&
              !sampleError &&
              !!result.missing && (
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
          ) : Codec === 'LOG' ? (
            <p>
              One line per event, with no header. One pair of outer double
              quotes is removed. Inner quotes are preserved.
            </p>
          ) : (
            <p>Continuous exports omit the header.</p>
          )}
        </div>
      </div>
    </>
  );
}
