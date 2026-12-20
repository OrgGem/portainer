import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import type { LogsyncSchedule } from '@api/types.gen';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';

import { Rule, Source } from './format';
import styles from './Logs.module.css';

const url = '/stacks/log-mappings/daily';

type Trim = {
  Mode: 'none' | 'space' | 'whitespace' | 'custom';
  Characters: string;
};
type Settings = {
  Pattern: string;
  Timezone: string;
  EveryMinutes: number;
  At: string;
  Left: Trim;
  Right: Trim;
};
type Schedule = {
  Settings: Settings;
  Service: string;
  Output: string;
  WorkerID: string;
  RuleVersion: number;
};
type Report = {
  At: string;
  Results: Array<{
    Date: string;
    Filename: string;
    Status: string;
    Problem: string;
    Rows: number;
    Bytes: number;
  }>;
};
type Status = {
  HostID: string;
  CollectorID: string;
  WorkerUID: string;
  State: string;
  Schedule: Schedule | null;
  Report: Report | null;
};
type Preview = { Filename: string; Line: string; From: string; Until: string };
type Props = {
  environmentId: number;
  rule: Rule;
  source: Source;
  dirty: boolean;
};

const defaultTrim: Trim = { Mode: 'none', Characters: '' };
const defaults: Settings = {
  Pattern: 'application_{YYYYMMDD}.{ext}',
  Timezone: 'UTC',
  At: '00:15',
  EveryMinutes: 0,
  Left: defaultTrim,
  Right: defaultTrim,
};

async function request<T>(
  environmentId: number,
  ruleId: string,
  body?: object
) {
  const params = { environmentId, ruleId };
  try {
    return (
      body
        ? await axios.post<T>(url, body, { params, timeout: 95000 })
        : await axios.get<T>(url, { params })
    ).data;
  } catch (error) {
    throw parseAxiosError(error, 'Unable to manage daily files');
  }
}

function TrimInput({
  side,
  value,
  update,
}: {
  side: string;
  value: Trim;
  update: (next: Trim) => void;
}) {
  return (
    <div className="space-y-2">
      <label className="block">
        Trim {side}
        <select
          className="form-control"
          value={value.Mode}
          onChange={(e) =>
            update({ Mode: e.target.value as Trim['Mode'], Characters: '' })
          }
        >
          <option value="none">Keep unchanged</option>
          <option value="space">Spaces only</option>
          <option value="whitespace">Whitespace (including tabs)</option>
          <option value="custom">Custom characters</option>
        </select>
      </label>
      {value.Mode === 'custom' && (
        <label className="block">
          Characters to trim at {side}
          <input
            className="form-control"
            value={value.Characters}
            maxLength={64}
            spellCheck={false}
            onChange={(e) => update({ ...value, Characters: e.target.value })}
          />
        </label>
      )}
    </div>
  );
}

export function DailyFiles({ environmentId, rule, source, dirty }: Props) {
  const [open, setOpen] = useState(false);
  const query = useQuery({
    queryKey: ['daily-files', environmentId, rule.ID, rule.Version],
    queryFn: () => request<Status>(environmentId, rule.ID),
    enabled: open,
    refetchOnWindowFocus: false,
    retry: false,
    cacheTime: 0,
  });
  return (
    <div className={styles.estimate}>
      <button
        type="button"
        className="btn btn-default"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        Daily files
      </button>
      {open && (
        <>
          {query.isLoading && <p>Loading schedule…</p>}
          {query.isError && (
            <p role="alert">{(query.error as Error).message}</p>
          )}
          {query.data && (
            <DailyForm
              key={query.data.CollectorID}
              environmentId={environmentId}
              rule={rule}
              source={source}
              dirty={dirty}
              status={query.data}
            />
          )}
          <button
            type="button"
            className="btn btn-link"
            disabled={query.isFetching}
            onClick={() => query.refetch()}
          >
            Refresh schedule
          </button>
        </>
      )}
    </div>
  );
}

function DailyForm({
  environmentId,
  rule,
  source,
  dirty,
  status,
}: Props & { status: Status }) {
  const client = useQueryClient();
  const schedule = status.Schedule;
  const [draft, setDraft] = useState(schedule?.Settings || defaults);
  const [directory, setDirectory] = useState(schedule?.Output || '');
  const [chosen, setChosen] = useState(
    schedule?.Service || rule.Definition.Service || source.Services?.[0] || ''
  );
  const settings = schedule?.Settings || draft;
  const output = schedule?.Output || directory;
  const service = source.StackID ? schedule?.Service || chosen : '';
  const [date, setDate] = useState(() =>
    new Date(Date.now() - 86400000).toISOString().slice(0, 10)
  );
  const [sample, setSample] = useState('');
  const [preview, setPreview] = useState<Preview>();
  const [last, setLast] = useState<Report>();
  const action = useMutation({
    mutationFn: async (kind: 'preview' | 'sync' | 'enable' | 'disable') => {
      const base = {
        Action: kind,
        HostID: status.HostID,
        CollectorID: status.CollectorID,
        WorkerID: schedule?.WorkerID || '',
      };
      const body = {
        ...base,
        RuleVersion: rule.Version,
        Settings: settings,
        Output: output,
        Service: service,
      };
      if (kind === 'preview') {
        const data = await request<Preview>(environmentId, rule.ID, {
          ...body,
          Date: date,
          Sample: sample,
        });
        setPreview(data);
        return;
      }
      const result = await request<Status>(
        environmentId,
        rule.ID,
        kind === 'disable'
          ? base
          : kind === 'sync'
            ? { ...body, Date: date }
            : body
      );
      if (kind === 'sync' && result.Report) setLast(result.Report);
      else {
        if (kind === 'disable' && schedule) {
          setDraft(schedule.Settings);
          setDirectory(schedule.Output);
          setChosen(schedule.Service);
        }
        client.setQueryData(
          ['daily-files', environmentId, rule.ID, rule.Version],
          result
        );
        client.invalidateQueries(['vector-collector', environmentId]);
      }
    },
    onError: (_, kind) => {
      if (kind === 'enable' || kind === 'disable') {
        client.invalidateQueries(['daily-files', environmentId, rule.ID]);
        client.invalidateQueries(['vector-collector', environmentId]);
      }
    },
  });
  const busy = action.isLoading;
  function edit(patch: Partial<Settings>) {
    setDraft({ ...settings, ...patch });
  }
  const custom = [settings.Left, settings.Right].some(
    (t) => t.Mode === 'custom' && !t.Characters
  );
  const invalid =
    dirty ||
    busy ||
    custom ||
    !settings.Pattern ||
    (!settings.EveryMinutes && !settings.At) ||
    (!!source.StackID && !service);
  return (
    <div className="mt-3 space-y-3">
      <strong>Daily files · {status.State}</strong>
      <p className="text-sm">
        Read filtered {rule.Definition.Format.Codec} files from the existing
        Host archive (v{rule.Version}). The worker writes separate files on this
        Docker host, even when Portainer is offline.
      </p>
      {dirty && (
        <p>
          Save the Host rule and wait for the collector before syncing daily
          files.
        </p>
      )}
      <fieldset
        disabled={busy}
        className="space-y-3"
        onChange={() => {
          setPreview(undefined);
          setLast(undefined);
          action.reset();
        }}
      >
        <fieldset disabled={!!schedule} className="space-y-3">
          {source.StackID > 0 && !rule.Definition.Service && (
            <label className="block">
              Archive service
              <select
                className="form-control"
                value={service}
                onChange={(e) => setChosen(e.target.value)}
              >
                {service && !(source.Services || []).includes(service) && (
                  <option value={service}>{service}</option>
                )}
                {source.Services?.map((s) => (
                  <option key={s}>{s}</option>
                ))}
              </select>
            </label>
          )}
          <label className="block">
            Daily directory on Docker host
            <input
              className="form-control"
              value={output}
              placeholder="/srv/portainer/logs/daily"
              onChange={(e) => setDirectory(e.target.value)}
            />
          </label>
          <div className="text-muted text-sm">
            Choose an empty directory (0700) outside the archive on first setup.
            The worker runs as UID {status.WorkerUID}. For rootless Docker, use
            the corresponding host UID. Daily files are retained until you
            remove them.
          </div>
          <label className="block">
            Filename pattern including extension
            <input
              className="form-control"
              value={settings.Pattern}
              maxLength={200}
              spellCheck={false}
              onChange={(e) => edit({ Pattern: e.target.value })}
            />
          </label>
          <div className="text-sm">
            Use <code>{'{YYYYMMDD}'}</code> or <code>{'{YYYY}-{MM}-{DD}'}</code>
            . <code>{'{ext}'}</code> keeps the source extension. A{' '}
            <code>.log</code> filename removes the outer CSV or TSV quotes from
            single-field records before trimming. Other records keep their
            encoding.
          </div>
          <div className="grid gap-3 md:grid-cols-3">
            <label>
              Timezone
              <select
                className="form-control"
                value={settings.Timezone}
                onChange={(e) => edit({ Timezone: e.target.value })}
              >
                <option>UTC</option>
                <option>Asia/Ho_Chi_Minh</option>
              </select>
            </label>
            <label>
              Sync frequency
              <select
                className="form-control"
                value={settings.EveryMinutes}
                onChange={(e) => {
                  const EveryMinutes = Number(e.target.value);
                  edit({
                    EveryMinutes,
                    At:
                      EveryMinutes === 0 && !settings.At
                        ? defaults.At
                        : settings.At,
                  });
                }}
              >
                <option value="0">Daily</option>
                <option value="15">Every 15 minutes</option>
                <option value="60">Hourly</option>
                <option value="360">Every 6 hours</option>
              </select>
            </label>
            {!settings.EveryMinutes && (
              <label>
                Local run time
                <input
                  className="form-control"
                  type="time"
                  value={settings.At}
                  onChange={(e) => edit({ At: e.target.value })}
                />
              </label>
            )}
          </div>
          <p className="text-sm">
            {settings.EveryMinutes
              ? 'Updates today and the previous two days.'
              : 'Publishes the previous two completed days.'}{' '}
            A first run checks the latest scheduled window immediately.
          </p>
          <div className="grid gap-3 md:grid-cols-2">
            <TrimInput
              side="start"
              value={settings.Left}
              update={(Left) => edit({ Left })}
            />
            <TrimInput
              side="end"
              value={settings.Right}
              update={(Right) => edit({ Right })}
            />
          </div>
          <p className="text-muted text-sm">
            Each custom character is removed repeatedly at the selected edge.
            Include a literal space to trim it too. Trim applies to the whole
            record, not individual fields.
          </p>
        </fieldset>
        <label className="block">
          File date for preview or manual sync
          <input
            className="form-control"
            type="date"
            value={date}
            onChange={(e) => setDate(e.target.value)}
          />
        </label>
        <label className="block">
          Optional sample line for preview
          <input
            className="form-control"
            placeholder="Paste a non-sensitive line"
            value={sample}
            maxLength={4096}
            onChange={(e) => setSample(e.target.value)}
          />
        </label>
      </fieldset>
      <div className="flex flex-wrap gap-2">
        <button
          type="button"
          className="btn btn-default"
          disabled={invalid || !date}
          onClick={() => action.mutate('preview')}
        >
          Preview output
        </button>
        <button
          type="button"
          className="btn btn-default"
          disabled={invalid || !date || !output}
          onClick={() => action.mutate('sync')}
        >
          Sync now
        </button>
        {schedule ? (
          <button
            type="button"
            className="btn btn-danger"
            disabled={busy}
            onClick={() => action.mutate('disable')}
          >
            Disable schedule
          </button>
        ) : (
          <button
            type="button"
            className="btn btn-primary"
            disabled={invalid || !output}
            onClick={() => action.mutate('enable')}
          >
            Enable schedule
          </button>
        )}
      </div>
      {schedule && (
        <p>
          Disable the schedule before changing the Host rule or daily file
          settings. Existing files will be retained.
        </p>
      )}
      {busy && <p role="status">Processing…</p>}
      {action.isError && <p role="alert">{(action.error as Error).message}</p>}
      {preview && (
        <div className={styles.preview}>
          <strong>Output preview</strong>
          <div className={styles.output}>
            {output && `${output.replace(/\/+$/, '')}/`}
            {preview.Filename}
          </div>
          <small>
            Source window · {preview.From} to {preview.Until} (exclusive)
          </small>
          {sample && (
            <div>
              Trimmed line <code className={styles.output}>{preview.Line}</code>
            </div>
          )}
        </div>
      )}
      {last && <Results title="Manual sync" report={last} />}
      {schedule && status.Report && (
        <Results title="Last scheduled run" report={status.Report} />
      )}
    </div>
  );
}

function Results({ title, report }: { title: string; report: Report }) {
  return (
    <div aria-live="polite">
      <strong>
        {title} · {new Date(report.At).toLocaleString()}
      </strong>
      {report.Results.map((r) => (
        <div key={r.Date}>
          {r.Filename || r.Date} · {r.Status} · {r.Rows} rows · {r.Bytes} bytes{' '}
          {r.Problem}
        </div>
      ))}
    </div>
  );
}

export function DailySchedules({
  environmentId,
  collector,
}: {
  environmentId: number;
  collector: {
    HostID?: string;
    ContainerID?: string;
    DailyWorkers?: Record<string, LogsyncSchedule>;
  };
}) {
  const client = useQueryClient();
  const remove = useMutation({
    mutationFn: async ([id, s]: [string, LogsyncSchedule]) =>
      request<Status>(environmentId, id, {
        Action: 'disable',
        WorkerID: s.WorkerID,
        HostID: collector.HostID,
        CollectorID: collector.ContainerID,
      }),
    onSuccess: () => {
      client.invalidateQueries(['vector-collector', environmentId]);
      client.invalidateQueries(['daily-files', environmentId]);
    },
    onError: () => {
      client.invalidateQueries(['vector-collector', environmentId]);
      client.invalidateQueries(['daily-files', environmentId]);
    },
  });
  const entries = Object.entries(collector.DailyWorkers || {});
  if (!entries.length) return null;
  return (
    <section className="space-y-2">
      <strong>Scheduled daily files</strong>
      {entries.map(([id, s]) => (
        <div className="flex flex-wrap items-center gap-3" key={id}>
          <code>
            {s.Output}/{s.Settings?.Pattern}
          </code>
          <span>
            {s.Service ? `${s.Service} · ` : ''}rule {id} · v{s.RuleVersion}
          </span>
          <button
            type="button"
            className="btn btn-default"
            disabled={remove.isLoading}
            onClick={() => remove.mutate([id, s])}
          >
            Disable schedule
          </button>
        </div>
      ))}
      {remove.isError && <p role="alert">{(remove.error as Error).message}</p>}
    </section>
  );
}
