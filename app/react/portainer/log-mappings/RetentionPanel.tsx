import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import {
  logRetention,
  logRetentionUpdate,
  logRetentionPreview,
} from '@api/sdk.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';

import { Environment, RetentionPolicy } from './format';
import styles from './Logs.module.css';

interface FileCount {
  Files: number;
  Bytes: number;
}
interface Report {
  CheckedAt: number;
  Continuous: FileCount;
  Manual: FileCount;
  Removed: FileCount;
  Failed: number;
  Problem?: string;
}
interface State {
  Version: number;
  LimitBytes: number;
  RemainingBytes: number;
  Destinations: { ID: string; Name: string }[];
  Policies: Record<string, RetentionPolicy> | null;
  Last: Record<string, Report> | null;
}
function bytes(n: number) {
  if (n < 1024) return `${n} B`;
  if (n < 1048576) return `${(n / 1024).toFixed(1)} KiB`;
  if (n < 1073741824) return `${(n / 1048576).toFixed(1)} MiB`;
  return `${(n / 1073741824).toFixed(2)} GiB`;
}
function count({ Files, Bytes }: FileCount) {
  return `${Files} file${Files === 1 ? '' : 's'} · ${bytes(Bytes)}`;
}

export function RetentionPanel({
  environments,
  initial,
}: {
  environments: Environment[];
  initial: string;
}) {
  const [env, setEnv] = useState(initial || String(environments[0]?.ID || ''));
  if (!environments.length)
    return <p>No accessible local Docker environments.</p>;
  return (
    <section aria-label="Host retention" className={styles.retention}>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <strong>Host log retention</strong>
          <div className="text-muted text-sm">
            Applies to all sources and all rule versions at this destination,
            including older exports from deleted rules.
          </div>
        </div>
        <label>
          Retention environment
          <select
            className="form-control"
            value={env}
            onChange={(e) => setEnv(e.target.value)}
          >
            {environments.map((e) => (
              <option key={e.ID} value={e.ID}>
                {e.Name}
              </option>
            ))}
          </select>
        </label>
      </div>
      <Destinations key={env} environmentId={Number(env)} />
    </section>
  );
}

function Destinations({ environmentId }: { environmentId: number }) {
  const [selected, select] = useState('');
  const query = useQuery({
    queryKey: ['log-retention', environmentId],
    queryFn: async () =>
      (await logRetention({ query: { environmentId } })).data as State,
    refetchOnWindowFocus: false,
    retry: false,
    cacheTime: 0,
  });
  const data = query.data;
  if (!data)
    return (
      <p role="status">
        {query.isLoading
          ? 'Loading retention settings…'
          : 'Cannot load retention settings.'}
      </p>
    );
  const destination =
    data.Destinations.find((d) => d.ID === selected) || data.Destinations[0];
  if (!destination)
    return (
      <p>
        Create a Host destination in Log export first. S3 retention is managed
        separately.
      </p>
    );
  const pressure = data.RemainingBytes <= data.LimitBytes * 0.1;
  return (
    <>
      <div className="flex flex-wrap items-end gap-4">
        <label>
          Host destination
          <select
            className="form-control"
            value={destination.ID}
            onChange={(e) => select(e.target.value)}
          >
            {data.Destinations.map((d) => (
              <option key={d.ID} value={d.ID}>
                {d.Name}
              </option>
            ))}
          </select>
        </label>
        <span className={styles.badge}>
          {data.Policies?.[destination.ID]
            ? 'Automatic cleanup on'
            : 'Automatic cleanup off'}
        </span>
        {data.LimitBytes > 0 ? (
          <div className={pressure ? 'text-danger' : 'text-muted'}>
            Shared quota · {bytes(data.RemainingBytes)} of{' '}
            {bytes(data.LimitBytes)} remaining
            {pressure && (
              <div>
                Low quota. Writes pause at the limit. Unexpired files are kept.
              </div>
            )}
          </div>
        ) : (
          <div role="alert">
            Host storage unavailable. You can still disable an existing policy.
          </div>
        )}
        <button
          type="button"
          className="btn btn-default btn-sm"
          onClick={() => query.refetch()}
        >
          Refresh status
        </button>
      </div>
      <PolicyEditor
        key={`${destination.ID}-${data.Version}`}
        destination={destination}
        environmentId={environmentId}
        data={data}
      />
    </>
  );
}

function PolicyEditor({
  environmentId,
  destination,
  data,
}: {
  environmentId: number;
  destination: { ID: string; Name: string };
  data: State;
}) {
  const client = useQueryClient();
  const policy = data.Policies?.[destination.ID];
  const last = data.Last?.[destination.ID];
  const [continuous, setContinuous] = useState(
    String(policy?.ContinuousDays ?? 14)
  );
  const [manual, setManual] = useState(String(policy?.ManualDays ?? 7));
  const [confirmed, setConfirmed] = useState(false);
  const params = { environmentId };
  const payload = {
    Version: data.Version,
    DestinationID: destination.ID,
    ContinuousDays: Number(continuous),
    ManualDays: Number(manual),
  };
  const valid =
    [continuous, manual].every((s) => /^\d+$/.test(s) && Number(s) <= 3650) &&
    (Number(continuous) > 0 || Number(manual) > 0);
  const preview = useMutation({
    mutationFn: async () => {
      try {
        return (
          await logRetentionPreview({
            query: params,
            body: { ...payload, Action: 'preview' },
          })
        ).data as Report;
      } catch (e) {
        throw parseAxiosError(e, 'Unable to preview cleanup');
      }
    },
  });
  const save = useMutation({
    mutationFn: async (Action: 'enable' | 'disable') => {
      try {
        await logRetentionUpdate({
          query: params,
          body: {
            ...payload,
            Action,
            ConfirmDelete: Action === 'enable' && confirmed,
          },
        });
      } catch (e) {
        throw parseAxiosError(e, 'Unable to update the retention policy');
      }
    },
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries(['log-retention', environmentId]),
        client.invalidateQueries(['log-mappings', environmentId, 'detail']),
      ]);
    },
  });
  function resetPreview() {
    preview.reset();
    setConfirmed(false);
  }
  const report = preview.data;
  return (
    <fieldset
      className="min-w-0 space-y-3"
      disabled={preview.isLoading || save.isLoading}
    >
      <div className="flex flex-wrap items-end gap-3">
        <label>
          Retention preset
          <select
            className="form-control"
            value={
              ['3/1', '7/3', '14/7', '30/7', '90/30'].includes(
                continuous + '/' + manual
              )
                ? continuous + '/' + manual
                : ''
            }
            onChange={(e) => {
              const [a, b] = e.target.value.split('/');
              setContinuous(a);
              setManual(b);
              resetPreview();
            }}
          >
            <option value="" disabled>
              Custom
            </option>
            <option value="3/1">Development · 3 / 1</option>
            <option value="7/3">Staging · 7 / 3</option>
            <option value="14/7">Standard · 14 / 7</option>
            <option value="30/7">Production · 30 / 7</option>
            <option value="90/30">Audit · 90 / 30</option>
          </select>
        </label>
        <label>
          Continuous export (days)
          <input
            className="form-control"
            type="number"
            min={0}
            max={3650}
            value={continuous}
            onChange={(e) => {
              setContinuous(e.target.value);
              resetPreview();
            }}
          />
        </label>
        <label>
          Export now (days)
          <input
            className="form-control"
            type="number"
            min={0}
            max={3650}
            value={manual}
            onChange={(e) => {
              setManual(e.target.value);
              resetPreview();
            }}
          />
        </label>
        <button
          type="button"
          disabled={!valid || !data.LimitBytes}
          className="btn btn-primary"
          onClick={() => {
            resetPreview();
            preview.mutate();
          }}
        >
          Preview cleanup
        </button>
        {policy && (
          <button
            type="button"
            className="btn btn-default"
            onClick={() => save.mutate('disable')}
          >
            Disable cleanup
          </button>
        )}
      </div>
      {policy && (
        <p className="text-sm">
          Saved policy · Continuous{' '}
          {policy.ContinuousDays
            ? policy.ContinuousDays + ' days'
            : 'indefinitely'}{' '}
          · Export now{' '}
          {policy.ManualDays ? policy.ManualDays + ' days' : 'indefinitely'}
        </p>
      )}
      <p className="text-muted text-sm">
        Use 0 to keep one type indefinitely. Closed hourly files and completed
        manual exports are checked at startup and every 15 minutes. Docker
        source logs are unaffected.
      </p>
      {!valid && (
        <p role="alert">
          Choose 0–3650 whole days, with at least one value above zero.
        </p>
      )}
      {last && (
        <div className="text-sm">
          Last check · {new Date(last.CheckedAt * 1000).toLocaleString()} ·
          Removed {count(last.Removed)}
          {last.Problem && <div role="alert">{last.Problem}</div>}
        </div>
      )}
      {preview.isError && (
        <p role="alert">{(preview.error as Error).message}</p>
      )}
      {save.isError && <p role="alert">{(save.error as Error).message}</p>}
      {report && (
        <div className={styles.estimate}>
          <strong role="status">
            Eligible now ·{' '}
            {count({
              Files: report.Continuous.Files + report.Manual.Files,
              Bytes: report.Continuous.Bytes + report.Manual.Bytes,
            })}
          </strong>
          <p>
            Continuous · {count(report.Continuous)} &nbsp; | &nbsp; Export now ·{' '}
            {count(report.Manual)}
          </p>
          {report.Failed > 0 ? (
            <p role="alert">
              Incomplete scan. Check storage access before enabling cleanup.
            </p>
          ) : (
            <>
              <label>
                <input
                  type="checkbox"
                  checked={confirmed}
                  onChange={(e) => setConfirmed(e.target.checked)}
                />{' '}
                I authorize permanent deletion of expired files in{' '}
                {destination.Name}, including existing files.
              </label>
              <div className="mt-2">
                <button
                  type="button"
                  className="btn btn-danger"
                  disabled={!confirmed}
                  onClick={() => save.mutate('enable')}
                >
                  {policy ? 'Update policy' : 'Enable automatic cleanup'}
                </button>
              </div>
            </>
          )}
        </div>
      )}
    </fieldset>
  );
}
