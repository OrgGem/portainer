import { useState } from 'react';
import { Search } from 'lucide-react';

import { Button } from '@@/buttons';
import { Input, Select } from '@@/form-components/Input';

import { LogFilters, MAX_LINES, RANGES, validateFilters } from './logSearch';
import styles from './LogView.module.css';

const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;

type Props = {
  value: LogFilters;
  onSubmit(filters: LogFilters): void;
};

export function LogFiltersForm({ value, onSubmit }: Props) {
  const [draft, setDraft] = useState(value);
  const error = validateFilters(draft);

  // Choices apply at once, typed values when the form is submitted.
  function change(changes: Partial<LogFilters>, submit = false) {
    const next = { ...draft, ...changes };
    setDraft(next);
    if (submit && !validateFilters(next)) {
      onSubmit(next);
    }
  }

  return (
    <form
      className={styles.filters}
      onSubmit={(e) => {
        e.preventDefault();
        if (!error) {
          onSubmit(draft);
        }
      }}
    >
      <div className={styles.row}>
        <label className={styles.field} htmlFor="log-range">
          Time range
          <Select
            id="log-range"
            data-cy="log-range-select"
            value={draft.range}
            options={RANGES.map((r) => ({ value: r.id, label: r.label }))}
            onChange={(e) => {
              const range = e.target.value as LogFilters['range'];
              change({ range }, range !== 'custom');
            }}
          />
        </label>
        {draft.range === 'custom' && (
          <>
            <label className={styles.field} htmlFor="log-from">
              From
              <Input
                id="log-from"
                data-cy="log-from-input"
                type="datetime-local"
                step="1"
                value={draft.from}
                onChange={(e) => change({ from: e.target.value })}
              />
            </label>
            <label className={styles.field} htmlFor="log-until">
              Until
              <Input
                id="log-until"
                data-cy="log-until-input"
                type="datetime-local"
                step="1"
                value={draft.until}
                onChange={(e) => change({ until: e.target.value })}
              />
            </label>
            <span className={styles.note}>Local time · {timezone}</span>
          </>
        )}
      </div>

      <div className={styles.row}>
        <label className={styles.keyword} htmlFor="log-keyword">
          Keyword
          <Input
            id="log-keyword"
            data-cy="log-keyword-input"
            type="search"
            maxLength={256}
            autoComplete="off"
            placeholder="Search the whole time range (!word excludes)"
            value={draft.keyword}
            onChange={(e) => change({ keyword: e.target.value })}
          />
        </label>
        <label className={styles.field} htmlFor="log-context">
          Lines around matches
          <Select
            id="log-context"
            data-cy="log-context-select"
            value={draft.context}
            disabled={!draft.keyword}
            options={[0, 2, 5, 10, 20].map((n) => ({
              value: n,
              label: String(n),
            }))}
            onChange={(e) => change({ context: Number(e.target.value) }, true)}
          />
        </label>
        <label className={styles.field} htmlFor="log-order">
          Show
          <Select
            id="log-order"
            data-cy="log-order-select"
            value={draft.order}
            options={[
              { value: 'newest', label: 'Newest in range' },
              { value: 'oldest', label: 'Oldest in range' },
            ]}
            onChange={(e) =>
              change({ order: e.target.value as LogFilters['order'] }, true)
            }
          />
        </label>
        <label className={styles.field} htmlFor="log-lines">
          Lines
          <Input
            id="log-lines"
            data-cy="log-lines-input"
            type="number"
            min={1}
            max={MAX_LINES}
            value={draft.limit || ''}
            onChange={(e) => change({ limit: Number(e.target.value) })}
          />
        </label>
        <Button
          type="submit"
          data-cy="log-search-button"
          icon={Search}
          disabled={!!error}
        >
          Search
        </Button>
      </div>
      {error && (
        <div role="alert" className="text-danger">
          {error}
        </div>
      )}
    </form>
  );
}
