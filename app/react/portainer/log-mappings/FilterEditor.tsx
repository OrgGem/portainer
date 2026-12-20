import { Plus, Trash2 } from 'lucide-react';

import { FilterCondition, LogFilter, validateFilter } from './format';

interface Props {
  filter?: LogFilter;
  postgres: boolean;
  access?: boolean;
  sourceListId?: string;
  text?: boolean;
  searchTarget?: 'Loki' | 'Elasticsearch';
  change: (filter?: LogFilter) => void;
}

export function FilterEditor({
  filter,
  postgres,
  access,
  text,
  change,
  searchTarget,
  sourceListId,
}: Props) {
  const prefix = searchTarget === 'Elasticsearch' ? 'Elasticsearch ' : '';
  const kind = access ? 'Access log' : text ? 'Text' : 'JSON';
  const rows = filter?.Conditions || [];
  const mode = filter?.Mode || 'AND';
  const error = validateFilter(filter);

  function update(i: number, patch: Partial<FilterCondition>) {
    change({
      Mode: mode,
      Conditions: rows.map((c, index) =>
        index === i ? { ...c, ...patch } : c
      ),
    });
  }

  function add() {
    const source = postgres
      ? [
          'app.user',
          'app.application_name',
          'app.dbname',
          'app.event_action',
          'app.status',
        ].find((s) => !rows.some((c) => c.Source === s))
      : access
        ? ['app.client_ip', 'app.method', 'app.status'].find(
            (s) => !rows.some((c) => c.Source === s)
          )
        : undefined;
    change({
      Mode: mode,
      Conditions: [
        ...rows,
        { Source: source || '', Operator: 'equals', Value: '' },
      ],
    });
  }

  return (
    <section
      aria-label={
        searchTarget ? `${searchTarget} ${kind} filter` : `${kind} filter`
      }
      className="space-y-3 rounded-lg border border-solid border-gray-4 p-4"
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <strong>{kind} filter</strong>
          <div className="text-muted text-sm">
            {searchTarget
              ? `Only matching events are sent to ${searchTarget}. Stop the export to edit its filter.`
              : rows.length
                ? 'Applies before field selection to continuous export and Export now.'
                : 'Export all eligible events or filter by structured fields.'}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {rows.length > 1 && (
            <select
              aria-label={prefix + 'Match conditions'}
              className="form-control w-auto"
              value={mode}
              onChange={(e) =>
                change({
                  Mode: e.target.value === 'OR' ? 'OR' : 'AND',
                  Conditions: rows,
                })
              }
            >
              <option value="AND">All conditions (AND)</option>
              <option value="OR">Any condition (OR)</option>
            </select>
          )}
          <button
            className="btn btn-default btn-sm"
            type="button"
            aria-label={prefix + 'Add condition'}
            onClick={add}
            disabled={rows.length >= 8}
          >
            <Plus size={14} aria-hidden="true" /> Add condition
          </button>
        </div>
      </div>
      {rows.map((c, i) => (
        <div key={i} className="flex flex-wrap items-end gap-3">
          <label className="min-w-[180px] flex-1">
            {access ? 'Access' : kind} field
            <input
              className="form-control"
              aria-label={`${prefix}Filter field ${i + 1}`}
              list={searchTarget ? sourceListId : 'filter-source-keys'}
              placeholder={
                access
                  ? 'app.client_ip'
                  : text
                    ? 'app.level'
                    : 'app.application_name'
              }
              value={c.Source}
              onChange={(e) => update(i, { Source: e.target.value })}
            />
          </label>
          <label>
            Operator
            <select
              className="form-control"
              aria-label={`${prefix}Filter operator ${i + 1}`}
              value={c.Operator}
              onChange={(e) =>
                update(i, {
                  Operator: e.target.value as FilterCondition['Operator'],
                })
              }
            >
              <option value="equals">Equals</option>
              <option value="contains">Contains</option>
              <option value="regex">Regex</option>
            </select>
          </label>
          <label className="min-w-[180px] flex-1">
            {c.Operator === 'regex' ? 'Pattern' : 'Value'}
            <input
              className="form-control"
              aria-label={`${prefix}Filter value ${i + 1}`}
              value={c.Value}
              maxLength={256}
              placeholder={c.Operator === 'regex' ? '^app-[ab]$' : 'Match text'}
              onChange={(e) => update(i, { Value: e.target.value })}
            />
          </label>
          <button
            type="button"
            className="btn btn-default"
            aria-label={`${prefix}Remove condition ${i + 1}`}
            onClick={() => {
              const next = rows.filter((_, index) => index !== i);
              change(
                next.length ? { Mode: mode, Conditions: next } : undefined
              );
            }}
          >
            <Trash2 size={15} aria-hidden="true" />
          </button>
        </div>
      ))}
      {!!rows.length && (
        <p className="text-muted text-sm">
          Case-sensitive. Missing or null values never match. Conditions belong
          to this rule. Do not enter secrets.
          {rows.some((c) => c.Operator === 'regex') &&
            ' Vector checks regex patterns on save. Use anchors for a full match.'}
        </p>
      )}
      {error && (
        <div role="alert" className="text-danger">
          {error}
        </div>
      )}
    </section>
  );
}
