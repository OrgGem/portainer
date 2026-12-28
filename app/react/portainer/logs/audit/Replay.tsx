import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';

import { Button } from '@@/buttons';

import { auditError, submit, useAuditQuery } from './api';
import { Notice, bytes, timestamp } from './common';
import { Preview, ReplayJob } from './types';
import styles from './Audit.module.css';

export function Replay({ id, current }: { id: string; current?: ReplayJob }) {
  const [from, setFrom] = useState('');
  const [to, setTo] = useState('');
  const params = {
    id,
    from: new Date(from).getTime() / 1000,
    to: new Date(to).getTime() / 1000,
  };
  const valid =
    params.from > 0 &&
    params.to > params.from &&
    params.to - params.from <= 31 * 86400;
  const preview = useMutation({
    mutationFn: () => submit<Preview>('vector/replay/preview', params),
  });
  const run = useMutation({
    mutationFn: () =>
      submit<ReplayJob>('vector/replay', {
        ...params,
        token: preview.data?.token,
      }),
    onSettled: () => preview.reset(),
  });
  const busy = preview.isLoading || run.isLoading;
  const failed = preview.error || run.error;
  const job = run.data || current;
  const path = `jobs/${encodeURIComponent(job?.id || '')}`;
  const state = useAuditQuery<ReplayJob>(path, {
    enabled: job?.state === 'Running',
    live: (result) => result?.state === 'Running',
  });
  const view = state.data || job;
  const running = view?.state === 'Running';
  const cancel = useMutation({
    mutationFn: () => submit(`${path}/cancel`, {}),
    onSuccess: () => state.refetch(),
  });
  const jobError = state.error || cancel.error;
  return (
    <details open={running || undefined}>
      <summary>Replay retained events</summary>
      <p>
        Choose a local time range in the past, up to 31 days. Replaying can
        create duplicates at the receiver.
      </p>
      {view && (
        <Notice warning={!!(jobError || view.error)}>
          {view.state} · {view.sent} sent · {timestamp(view.from)} –{' '}
          {timestamp(view.to)}
          {view.error && <p>{view.error}</p>}
          {!!jobError && <p>{auditError(jobError)}</p>}
          {running && (
            <div className={styles.row}>
              <Button
                color="link"
                disabled={state.isFetching}
                onClick={() => state.refetch()}
                data-cy="audit-job-refresh"
              >
                Refresh job
              </Button>
              <Button
                color="link"
                disabled={cancel.isLoading}
                onClick={() => cancel.mutate()}
                data-cy="audit-job-cancel"
              >
                Cancel replay
              </Button>
            </div>
          )}
        </Notice>
      )}
      <div className={styles.inputs}>
        <label>
          Replay from
          <input
            className="form-control"
            type="datetime-local"
            disabled={busy}
            value={from}
            onChange={(e) => {
              setFrom(e.target.value);
              preview.reset();
            }}
          />
        </label>
        <label>
          Replay until
          <input
            className="form-control"
            type="datetime-local"
            disabled={busy}
            value={to}
            onChange={(e) => {
              setTo(e.target.value);
              preview.reset();
            }}
          />
        </label>
      </div>
      {!!failed && <Notice warning>{auditError(failed)}</Notice>}
      {preview.data && (
        <Notice warning>
          {preview.data.unknown ? 'Unknown number of' : preview.data.count}{' '}
          events · {bytes(preview.data.bytes)}
        </Notice>
      )}
      <Button
        color={preview.data ? 'warning' : 'default'}
        disabled={!valid || busy || running}
        data-cy="audit-replay"
        onClick={() => (preview.data ? run.mutate() : preview.mutate())}
      >
        {preview.data ? 'Confirm replay' : 'Preview replay'}
      </Button>
    </details>
  );
}
