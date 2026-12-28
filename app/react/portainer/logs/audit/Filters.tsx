import { useState } from 'react';
import { Search, SlidersHorizontal } from 'lucide-react';

import { Button } from '@@/buttons';

import { categories, Source } from './types';
import { Filter, initialFilter, interval, recent } from './eventQuery';
import styles from './Audit.module.css';

const actors = {
  user: 'User',
  api_token: 'API token',
  webhook: 'Webhook',
  gitops: 'GitOps',
  system: 'System',
  unknown: 'Unknown',
};
const basicResults = { succeeded: 'Succeeded', failed: 'Failed' };
const results = {
  ...basicResults,
  denied: 'Denied',
  waiting: 'Waiting',
  accepted: 'Accepted',
  cancelled: 'Cancelled',
  unknown: 'Unknown',
};
const methods = {
  internal: 'Internal',
  ldap: 'LDAP',
  oauth: 'OAuth',
  unknown: 'Unknown',
};

export function Filters({
  source,
  filter,
  onApply,
}: {
  source: Source;
  filter: Filter;
  onApply(next: Filter): void;
}) {
  const auth = source === 'authentication';
  const [draft, setDraft] = useState(filter);
  const [open, setOpen] = useState(!!filter.correlationId || !!filter.actorId);
  const valid = !!interval(draft);
  const dirty = Object.keys(filter).some(
    (name) => filter[name as keyof Filter] !== draft[name as keyof Filter]
  );

  function inputField(
    name: keyof Filter,
    label: string,
    options?: Record<string, string>
  ) {
    const date = name === 'from' || name === 'to';
    const numeric = ['actorId', 'stackId', 'environmentId'].includes(name);
    return (
      <label>
        {label}
        {options ? (
          <select
            className="form-control"
            value={draft[name]}
            onChange={(e) => setDraft({ ...draft, [name]: e.target.value })}
          >
            <option value="">All</option>
            {Object.entries(options).map(([key, text]) => (
              <option key={key} value={key}>
                {text}
              </option>
            ))}
          </select>
        ) : (
          <input
            className="form-control"
            type={date ? 'date' : 'text'}
            required={date}
            value={draft[name]}
            inputMode={numeric ? 'numeric' : undefined}
            maxLength={numeric ? 16 : 128}
            onChange={(e) => {
              if (
                !numeric ||
                !e.target.value ||
                /^[1-9]\d*$/.test(e.target.value)
              )
                setDraft({ ...draft, [name]: e.target.value });
            }}
          />
        )}
      </label>
    );
  }

  return (
    <form
      className={styles.filter}
      onSubmit={(e) => {
        e.preventDefault();
        if (valid) onApply(draft);
      }}
    >
      <div className={styles.row}>
        <div className={styles.quick}>
          {[1, 7, 30].map((days) => (
            <button
              key={days}
              type="button"
              onClick={() => {
                const next = { ...draft, ...recent(days) };
                setDraft(next);
                onApply(next);
              }}
            >
              {days === 1 ? 'Today' : `Last ${days} days`}
            </button>
          ))}
        </div>
        <small>Local time · Both dates included · Up to 31 days</small>
      </div>
      <div className={styles.inputs}>
        {inputField('from', 'From')}
        {inputField('to', 'Through')}
        {inputField('actor', auth ? 'User' : 'Actor')}
        {auth
          ? inputField('method', 'Authentication method', methods)
          : inputField('category', 'Category', categories)}
        {inputField('result', 'Result', auth ? basicResults : results)}
        {auth ? inputField('origin', 'Origin') : inputField('q', 'Search')}
        {open && (
          <>
            {!auth && (
              <>
                {inputField('actorType', 'Actor type', actors)}
                {inputField('environmentId', 'Environment ID')}
                {inputField('stackId', 'Stack ID')}
                {inputField('containerId', 'Container ID')}
                {inputField('correlationId', 'Correlation ID')}
                {inputField('origin', 'Origin')}
              </>
            )}
            {inputField('actorId', 'User ID')}
            {inputField(
              'action',
              'Action',
              auth ? { login: 'Login', logout: 'Logout' } : undefined
            )}
            {auth && inputField('q', 'Search')}
          </>
        )}
      </div>
      {!valid && <div role="alert">Choose a valid range of up to 31 days.</div>}
      <div className={styles.row}>
        <Button
          type="submit"
          icon={Search}
          disabled={!valid}
          data-cy="audit-apply"
        >
          Apply filters
        </Button>
        <Button
          color="default"
          icon={SlidersHorizontal}
          aria-expanded={open}
          onClick={() => setOpen(!open)}
          data-cy="audit-more"
        >
          {open ? 'Fewer filters' : 'More filters'}
        </Button>
        <Button
          color="link"
          onClick={() => {
            const next = initialFilter();
            setDraft(next);
            onApply(next);
          }}
          data-cy="audit-reset"
        >
          Reset
        </Button>
        {dirty && <small>Apply changes to update the table and CSV.</small>}
      </div>
    </form>
  );
}
