import { PropsWithChildren, useState } from 'react';
import { isAxiosError } from 'axios';
import {
  CheckCircle,
  HardDrive,
  ListFilter,
  Settings2,
  Waypoints,
} from 'lucide-react';

import { PageHeader } from '@@/PageHeader';
import { Button } from '@@/buttons';

import { AuditEvents } from './AuditEvents';
import { AuditSettings } from './AuditSettings';
import { auditError, useAuditQuery } from './api';
import { ReceiverStatus } from './Vector';
import { Notice, Segments, bytes, timestamp } from './common';
import { Settings, Source, Status } from './types';
import styles from './Audit.module.css';

const history = ['Audit events', 'Legacy stack history'] as const;

function actorFilter() {
  const params = new URLSearchParams(window.location.hash.split('?')[1]);
  const value = params.get('actorId') || '';
  return /^[1-9]\d{0,15}$/.test(value) ? value : '';
}

function normalize(s: Settings): Settings {
  return {
    ...s,
    destinations: (s.destinations || []).map((d) => ({
      ...d,
      categories: d.categories || [],
    })),
  };
}

export function AuditPage({
  source,
  children,
}: PropsWithChildren<{ source: Source }>) {
  const auth = source === 'authentication';
  const title = auth ? 'User authentication logs' : 'User activity logs';
  const [actorId] = useState(() => (auth ? '' : actorFilter()));
  const [mode, setMode] = useState<(typeof history)[number]>();
  const [editing, setEditing] = useState(false);
  const [live, setLive] = useState(false);
  const [saved, setSaved] = useState(false);
  const cfg = useAuditQuery<Settings>('settings');
  const status = useAuditQuery<Status>('status', {
    enabled: !!cfg.data && !cfg.isError,
    live: live && !editing,
  });
  const settings = cfg.data && !cfg.isError ? normalize(cfg.data) : undefined;
  const legacyOnly =
    isAxiosError(cfg.error) && cfg.error.response?.status === 404;
  const selected =
    mode ||
    (settings?.enabled || actorId ? 'Audit events' : 'Legacy stack history');
  const legacy =
    legacyOnly ||
    (settings &&
      (auth ? !settings.enabled : selected === 'Legacy stack history'));

  return (
    <>
      <PageHeader title={title} breadcrumbs={title} reload />
      <div className={styles.page}>
        {cfg.isLoading && <div role="status">Loading audit settings…</div>}
        {cfg.isError && !legacyOnly && (
          <Notice warning>
            {auditError(cfg.error)}{' '}
            <Button
              color="link"
              onClick={() => cfg.refetch()}
              data-cy="audit-retry"
            >
              Retry
            </Button>
          </Notice>
        )}
        {settings && (
          <>
            <section className={styles.panel} aria-label="Audit overview">
              <div className={styles.toolbar}>
                {auth ? (
                  <strong>Authentication records</strong>
                ) : (
                  <Segments
                    label="Activity source"
                    value={selected}
                    options={history}
                    onChange={setMode}
                  />
                )}
                <div className={styles.row}>
                  <label className={styles.check}>
                    <input
                      type="checkbox"
                      checked={live}
                      onChange={(e) => setLive(e.target.checked)}
                    />
                    {legacy ? 'Refresh health' : 'Auto-refresh'} · 30s
                  </label>
                  <Button
                    color="default"
                    icon={Settings2}
                    aria-haspopup="dialog"
                    data-cy="audit-settings"
                    onClick={() => {
                      setEditing(true);
                      setSaved(false);
                    }}
                  >
                    Audit settings
                  </Button>
                </div>
              </div>
              {status.isError && (
                <Notice warning>
                  Health unavailable. {auditError(status.error)}
                </Notice>
              )}
              {status.data && !status.isError && (
                <Health status={status.data} settings={settings} />
              )}
              {!settings.enabled && !auth && !legacy && (
                <Notice>
                  Activity recording is off. Enable it in Audit settings to
                  capture new events. Retained records remain searchable.
                </Notice>
              )}
              {saved && (
                <div className={styles.row} role="status">
                  <CheckCircle size={16} />
                  Audit settings saved.
                </div>
              )}
            </section>
            {!legacy && (
              <AuditEvents
                source={source}
                live={live && !editing}
                actorId={actorId}
              />
            )}
            {editing && (
              <AuditSettings
                settings={settings}
                status={status.data}
                onClose={() => setEditing(false)}
                onReload={() => {
                  setEditing(false);
                  cfg.refetch();
                }}
                onSaved={(updated) => {
                  setEditing(false);
                  setSaved(true);
                  if (updated.enabled !== settings.enabled) setMode(undefined);
                  cfg.refetch();
                  status.refetch();
                }}
              />
            )}
          </>
        )}
      </div>
      {legacy && children}
    </>
  );
}

function Health({ status, settings }: { status: Status; settings: Settings }) {
  const targets = status.destinations || [];
  const enabled = settings.destinations.filter((d) => d.enabled);
  const warning = targets.some((t) => t.lastError || t.gap || t.rejected);
  return (
    <>
      <div className={styles.health}>
        <div>
          <strong>
            <span className={styles.dot} data-on={status.recording} />
            Activity{' '}
            {status.recording
              ? 'recording'
              : settings.enabled
                ? 'unavailable'
                : 'off'}
          </strong>
          <small>
            {status.startedAt
              ? `Since ${timestamp(status.startedAt)}`
              : 'New events only'}
          </small>
        </div>
        <div>
          <strong>
            <ListFilter size={15} /> {status.count.toLocaleString()} recorded
          </strong>
          <small>
            {status.buffered} buffered · {status.dropped} dropped
          </small>
        </div>
        <div>
          <strong>
            <HardDrive size={15} /> {bytes(status.usedBytes)} /{' '}
            {bytes(settings.quotaMiB * 1024 ** 2)}
          </strong>
          <small>
            Activity {settings.activityDays} days · Authentication{' '}
            {settings.authenticationDays} days
          </small>
        </div>
        <div>
          <strong>
            <Waypoints size={15} />
            Vector
          </strong>
          <small>
            {!enabled.length
              ? 'Off'
              : warning
                ? 'Check forwarding'
                : enabled.length === 1
                  ? targets.find((t) => t.id === enabled[0].id)?.state ||
                    'Pending'
                  : `${enabled.length} destinations`}
          </small>
        </div>
      </div>
      {(status.partial || status.message || status.dropped > 0 || warning) && (
        <Notice warning>
          {status.message ||
            (warning
              ? 'Check Vector in recording health.'
              : 'History may be incomplete. Check disk space, permissions and recording health.')}
        </Notice>
      )}
      <details>
        <summary>Recording health</summary>
        <div className={styles.row}>
          <span>Last write · {timestamp(status.lastWrite)}</span>
          <span>Oldest retained · {timestamp(status.oldest)}</span>
          <span>Free on disk · {bytes(status.freeBytes)}</span>
        </div>
        {targets.map((t) => (
          <div key={t.id}>
            <strong>
              {settings.destinations.find((d) => d.id === t.id)?.name || t.id}
            </strong>
            <ReceiverStatus status={t} />
          </div>
        ))}
      </details>
    </>
  );
}
