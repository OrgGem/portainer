import { useState } from 'react';

import { Button } from '@@/buttons';

import { Actor, AuditEvent, Source } from './types';
import { Drawer, Notice, Segments, timestamp } from './common';
import { auditError, useAuditQuery } from './api';
import styles from './Audit.module.css';

export function actorName(actor?: Actor) {
  return actor?.name || actor?.type?.replaceAll('_', ' ') || 'Unknown';
}

export function targetName(event: AuditEvent) {
  return (
    event.targetName ||
    event.targetId ||
    event.containerId ||
    (event.stackId ? `Stack ${event.stackId}` : event.targetType || '—')
  );
}

function actorText(actor?: Actor) {
  return [actorName(actor), actor?.id ? `#${actor.id}` : '']
    .filter(Boolean)
    .join(' ');
}

export function EventDetails({
  id,
  source,
  onClose,
  onRelated,
}: {
  id: string;
  source: Source;
  onClose(): void;
  onRelated(correlationId: string): void;
}) {
  const { data, error, isError } = useAuditQuery<AuditEvent>(
    `events/${encodeURIComponent(id)}`,
    { params: { source } }
  );
  return (
    <Drawer title="Event details" onClose={onClose}>
      {isError && <Notice warning>{auditError(error)}</Notice>}
      {!isError && !data && <div role="status">Loading event…</div>}
      {!isError && data && (
        <Details event={data} source={source} onRelated={onRelated} />
      )}
    </Drawer>
  );
}

const tabs = ['Summary', 'Changes', 'Safe JSON'] as const;

function Details({
  event,
  source,
  onRelated,
}: {
  event: AuditEvent;
  source: Source;
  onRelated(id: string): void;
}) {
  const [tab, setTab] = useState<(typeof tabs)[number]>('Summary');
  const changes = Object.entries(event.changes || {});
  const fields = {
    'Event ID': event.id,
    Time: timestamp(event.timestamp),
    Actor: actorText(event.actor),
    'Actor type': event.actor?.type,
    'Initiated by': event.initiatedBy && actorText(event.initiatedBy),
    'Approved by': event.approvedBy && actorText(event.approvedBy),
    'Executed as': event.executedAs && actorText(event.executedAs),
    Category: event.category,
    Action: event.action,
    Result: event.result,
    Origin: event.origin,
    Method: event.method,
    'Reason code': event.reasonCode,
    'HTTP status': event.statusCode,
    'Duration (ms)': event.durationMs,
    'Environment ID': event.environmentId,
    'Host ID': event.hostId,
    'Stack ID': event.stackId,
    'Container ID': event.containerId,
    Target: event.targetName,
    'Target type': event.targetType,
    'Target ID': event.targetId,
    'Correlation ID': event.correlationId,
    'Parent event ID': event.parentEventId,
    'Run ID': event.runId,
    Commit: event.commit,
    Revision: event.revision,
  };
  return (
    <>
      <div className={styles.row}>
        <strong>{event.action}</strong>
        <Result value={event.result} />
      </div>
      {event.truncated && (
        <Notice warning>Some fields were shortened before recording.</Notice>
      )}
      <Segments
        label="Event view"
        options={tabs}
        value={tab}
        onChange={setTab}
      />
      {tab === 'Summary' && (
        <dl className={styles.fields}>
          {Object.entries(fields).map(
            ([key, value]) =>
              value !== undefined &&
              value !== null &&
              value !== '' && (
                <div key={key}>
                  <dt>{key}</dt>
                  <dd>{value}</dd>
                </div>
              )
          )}
        </dl>
      )}
      {tab === 'Changes' &&
        (changes.length ? (
          <div className={styles.scroll}>
            <table>
              <thead>
                <tr>
                  <th>Field</th>
                  <th>Before</th>
                  <th>After</th>
                </tr>
              </thead>
              <tbody>
                {changes.map(([name, change]) => (
                  <tr key={name}>
                    <th>{name}</th>
                    <td>{JSON.stringify(change.before) ?? 'Unknown'}</td>
                    <td>{JSON.stringify(change.after) ?? 'Unknown'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p>No field changes were recorded for this event.</p>
        ))}
      {tab === 'Safe JSON' && (
        <pre className={styles.json}>{JSON.stringify(event, null, 2)}</pre>
      )}
      {source === 'activity' && event.correlationId && (
        <Button
          data-cy="audit-related"
          onClick={() => onRelated(event.correlationId!)}
        >
          Related events in this date range
        </Button>
      )}
      {source === 'authentication' && !!event.actor?.id && (
        <a
          href={`#!/activity-logs?actorId=${encodeURIComponent(event.actor.id)}`}
        >
          View activity for this user
        </a>
      )}
    </>
  );
}

export function Result({ value }: { value: string }) {
  return (
    <span className={styles.result} data-result={value}>
      {value || 'Unknown'}
    </span>
  );
}
