import { useState } from 'react';
import {
  ChevronLeft,
  ChevronRight,
  Download,
  History,
  RefreshCw,
} from 'lucide-react';

import { Button } from '@@/buttons';

import { useExportLogs } from '../useExportLogs';

import { actorName, EventDetails, Result, targetName } from './EventDetails';
import { Filters } from './Filters';
import { auditError, useAuditQuery } from './api';
import { Notice, timestamp } from './common';
import { Filter, initialFilter, toQuery } from './eventQuery';
import { AuditPageData, Source } from './types';
import styles from './Audit.module.css';

type Navigation = {
  previous: string[];
  cursor?: string;
  snapshot?: string;
};

export function AuditEvents({
  source,
  live,
  actorId,
}: {
  source: Source;
  live: boolean;
  actorId?: string;
}) {
  const auth = source === 'authentication';
  const [filter, setFilter] = useState(() => initialFilter(actorId));
  const [limit, setLimit] = useState(25);
  const [selection, setSelection] = useState('');
  const [page, setPage] = useState<Navigation>({ previous: [] });
  const request = { source, ...toQuery(filter), snapshot: page.snapshot };
  const logs = useAuditQuery<AuditPageData>('events', {
    params: { ...request, limit, cursor: page.cursor },
    live: live && !page.snapshot && !selection,
  });
  const csv = useExportLogs('audit/events');
  const data = logs.isError ? undefined : logs.data;
  const items = data?.items || [];
  const unavailable = data && !data.sourceStatus?.available;
  const incomplete = data?.partial || data?.sourceStatus?.partial;

  function apply(next: Filter) {
    setPage({ previous: [] });
    setFilter(next);
    csv.reset();
  }

  function latest() {
    apply(filter);
    if (!page.snapshot) logs.refetch();
  }

  return (
    <section
      className={styles.panel}
      aria-label={auth ? 'Authentication events' : 'Audit events'}
    >
      <Filters
        key={JSON.stringify(filter)}
        source={source}
        filter={filter}
        onApply={apply}
      />
      <div className={styles.toolbar}>
        <strong>
          <History size={17} /> {auth ? 'Authentication' : 'Activity'} events
        </strong>
        <div className={styles.row}>
          {page.snapshot && (
            <small>Showing a snapshot. Refresh to see the latest events.</small>
          )}
          <Button
            color="default"
            disabled={logs.isFetching}
            onClick={latest}
            icon={RefreshCw}
            data-cy="audit-refresh"
          >
            Refresh
          </Button>
          <Button
            data-cy={`${source}-logs-export-csv-button`}
            color="default"
            icon={Download}
            disabled={
              !data ||
              !data.snapshot ||
              logs.isFetching ||
              incomplete ||
              unavailable ||
              csv.isLoading
            }
            onClick={() => csv.mutate({ ...request, snapshot: data?.snapshot })}
          >
            {csv.isLoading ? 'Exporting…' : 'Export as CSV'}
          </Button>
        </div>
      </div>
      {auth && (
        <small>
          Repeated rate-limited attempts are sampled. The count shows attempts
          omitted since the previous sample.
        </small>
      )}
      {logs.isError && <Notice warning>{auditError(logs.error)}</Notice>}
      {csv.isError && (
        <Notice warning>
          {csv.error instanceof Error
            ? csv.error.message
            : 'CSV export failed.'}
        </Notice>
      )}
      {(unavailable || incomplete || data?.sourceStatus?.message) && (
        <Notice warning={!!(unavailable || incomplete)}>
          {data?.sourceStatus?.message || 'Some records are unavailable.'}
          {(unavailable || incomplete) &&
            ' CSV export requires a complete source.'}
        </Notice>
      )}
      {logs.isLoading && (
        <div className={styles.empty} role="status">
          Loading events…
        </div>
      )}
      {data && !unavailable && (
        <>
          {items.length ? (
            <div className={styles.scroll}>
              <table data-cy={`${source}-logs-datatable`}>
                <thead>
                  <tr>
                    <th>Time</th>
                    <th>{auth ? 'User' : 'Actor'}</th>
                    <th>Action</th>
                    {auth ? (
                      <>
                        <th>Method</th>
                        <th>HTTP status</th>
                      </>
                    ) : (
                      <>
                        <th>Target</th>
                        <th>Environment</th>
                      </>
                    )}
                    <th>Result</th>
                    <th>Origin</th>
                    <th>Details</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((event) => (
                    <tr key={event.id}>
                      <td>{timestamp(event.timestamp)}</td>
                      <td>
                        {actorName(event.actor)}
                        {!auth && event.actor?.name && (
                          <small>
                            {event.actor.type?.replaceAll('_', ' ')}
                          </small>
                        )}
                      </td>
                      <td>
                        {event.action}
                        <small>{event.category}</small>
                      </td>
                      {auth ? (
                        <>
                          <td>{event.method || 'Unknown'}</td>
                          <td>{event.statusCode || '—'}</td>
                        </>
                      ) : (
                        <>
                          <td>
                            {targetName(event)}
                            <small>{event.targetType}</small>
                          </td>
                          <td>
                            {event.environmentId
                              ? `#${event.environmentId}`
                              : '—'}
                          </td>
                        </>
                      )}
                      <td>
                        <Result value={event.result} />
                        {event.rateLimited && (
                          <small>
                            Sampled · {event.suppressedRateLimited || 0}{' '}
                            suppressed
                          </small>
                        )}
                      </td>
                      <td>{event.origin || '—'}</td>
                      <td>
                        <Button
                          color="link"
                          onClick={() => setSelection(event.id)}
                          data-cy={`audit-inspect-${event.id}`}
                        >
                          Inspect
                        </Button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <div className={styles.empty}>
              {data.nextCursor
                ? 'No matches in this batch. Continue to scan older events.'
                : 'No events match the selected filters.'}
            </div>
          )}
          <div className={styles.toolbar}>
            <label className={styles.row}>
              Items per page
              <select
                className="form-control"
                value={limit}
                onChange={(e) => {
                  setLimit(Number(e.target.value));
                  apply(filter);
                }}
              >
                {[10, 25, 50, 100].map((n) => (
                  <option key={n}>{n}</option>
                ))}
              </select>
            </label>
            <div className={styles.row}>
              <Button
                color="default"
                icon={ChevronLeft}
                data-cy="audit-previous"
                disabled={!page.previous.length || logs.isFetching}
                onClick={() => {
                  setPage({
                    ...page,
                    cursor: page.previous.at(-1) || undefined,
                    previous: page.previous.slice(0, -1),
                  });
                }}
              >
                Previous
              </Button>
              <span>Page {page.previous.length + 1}</span>
              <Button
                color="default"
                icon={ChevronRight}
                data-cy="audit-next"
                disabled={!data.nextCursor || logs.isFetching}
                onClick={() => {
                  setPage({
                    previous: [...page.previous, page.cursor || ''],
                    cursor: data.nextCursor,
                    snapshot: data.snapshot,
                  });
                }}
              >
                Next
              </Button>
            </div>
          </div>
        </>
      )}
      {selection && !logs.isError && (
        <EventDetails
          source={source}
          id={selection}
          onClose={() => setSelection('')}
          onRelated={(correlationId) => {
            setSelection('');
            apply({
              ...initialFilter(),
              from: filter.from,
              to: filter.to,
              correlationId,
            });
          }}
        />
      )}
    </section>
  );
}
