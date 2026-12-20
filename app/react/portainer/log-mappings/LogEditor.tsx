import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useCurrentStateAndParams } from '@uirouter/react';

import { logCollector, logMappings } from '@api/sdk.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';
import { notifySuccess } from '@/portainer/services/notifications';

import { Link } from '@@/Link';

import styles from './Logs.module.css';
import { changeMapping, RoutingProgress } from './routing';
import {
  changeCodec,
  containerArchive,
  Definition,
  Details,
  mappingDetails,
  Source,
  presets,
  validate,
  validateFilter,
  withSearchFields,
} from './format';
import { DailyFiles } from './DailyFiles';
import { HostExport } from './HostExport';
import { SearchExport } from './SearchExport';
import { FilterEditor } from './FilterEditor';
import { FieldEditor } from './FieldEditor';

export function LogEditor({
  environmentId,
  stackId,
  containerId,
}: {
  environmentId: number;
  stackId?: number;
  containerId?: string;
}) {
  const { params } = useCurrentStateAndParams();
  const query = useQuery({
    queryKey: ['log-mappings', environmentId, 'detail'],
    queryFn: async () =>
      mappingDetails(
        (await logMappings({ query: { environmentId, detail: 1 } })).data
      ),
    refetchOnWindowFocus: false,
    retry: false,
    cacheTime: 0,
  });
  if (query.isError)
    return (
      <div role="alert">
        Cannot load log settings. Docker administrator access is required.
      </div>
    );
  if (!query.data) return <p>Loading log settings…</p>;
  const env = query.data;
  const source = env.Sources.find((s) =>
    stackId ? s.StackID === stackId : s.ID === `container/${containerId}`
  );
  if (!source)
    return (
      <p>
        Source unavailable. Compose containers inherit settings from their
        stack.
      </p>
    );
  return (
    <Editor
      key={`${source.ID}/${params.ruleId || ''}`}
      env={env}
      source={source}
      initialId={String(
        params.ruleId ||
          env.Config.Rules.find((r) => r.SourceID === source.ID)?.ID ||
          ''
      )}
    />
  );
}

function Editor({
  env,
  source,
  initialId,
}: {
  env: Details;
  source: Source;
  initialId: string;
}) {
  const client = useQueryClient();
  const config = env.Config;
  const checkStop = !!(env.Global && env.Managed);
  const collector = useQuery({
    queryKey: ['vector-collector', env.ID],
    queryFn: async () =>
      (await logCollector({ query: { environmentId: env.ID } })).data,
    enabled: checkStop,
    retry: false,
    refetchInterval: (data) => (data?.PendingStop ? 4000 : 15000),
    refetchOnWindowFocus: false,
    cacheTime: 0,
  });
  // Match the server's environment-wide lock while a stop is outstanding.
  // A second stop must always remain available, including when offline.
  const editLocked =
    checkStop &&
    (!collector.data ||
      collector.isError ||
      collector.data.PendingStop ||
      collector.isLoading);

  const destinations = config.Destinations.filter(
    (d) => d.Kind !== 'Loki' && d.Kind !== 'Elasticsearch'
  );
  const rules = config.Rules.filter(
    (r) =>
      r.SourceID === source.ID &&
      !config.SearchBindings?.[r.Definition.DestinationID]
  );
  const [selected, select] = useState(() =>
    config.Rules.some(
      (r) =>
        r.ID === initialId &&
        config.SearchBindings?.[r.Definition.DestinationID]
    )
      ? rules[0]?.ID || ''
      : initialId
  );
  const current = rules.find((r) => r.ID === selected);
  const templates = [
    ...presets,
    ...config.Templates.filter((t) => t.SourceID === source.ID),
  ];
  const [destination, setDestination] = useState('');
  const [kind, setKind] = useState('Host');
  const [name, setName] = useState('');
  const [deleting, setDeleting] = useState(false);
  const [rawError, setRawError] = useState('');
  const [resetToken, setResetToken] = useState(0);
  function fresh(): Definition {
    const template =
      destinations[0]?.Kind === 'Host' ? containerArchive : presets[0];
    return {
      DestinationID: destinations[0]?.ID || '',
      Service: '',
      Path: 'logs',
      Parser: 'text',
      Stream: 'both',
      TemplateID: template.ID,
      Format: template.Format,
    };
  }
  const [draft, setDraft] = useState<Definition>(
    () => current?.Definition || fresh()
  );
  const { Format: format } = draft;
  const dirty = JSON.stringify(draft) !== JSON.stringify(current?.Definition);
  const savedRule =
    current &&
    config.Destinations.some(
      (d) =>
        d.ID === current.Definition.DestinationID &&
        (d.Kind === 'Host' || config.S3Bindings?.[d.ID])
    );
  const target = config.Destinations.find((t) => t.ID === draft.DestinationID);
  const searchFields =
    target?.Kind === 'Host' && format.Codec !== 'LOG'
      ? withSearchFields(format.Fields, !!source.StackID)
      : format.Fields;
  const retention = target && config.Retention?.[target.ID];
  const replica = source.Containers.find(
    (c) => !draft.Service || draft.Service === c.Service
  );
  const invalidPath = !draft.Path.split('/').every((s) =>
    /^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$/.test(s)
  );
  const duplicate = rules.some(
    (r) =>
      r.ID !== selected &&
      r.Definition.Service === draft.Service &&
      r.Definition.DestinationID === draft.DestinationID
  );
  const mutation = useMutation({
    mutationFn: async (Action: string) => {
      try {
        return await changeMapping(env.ID, {
          Version: config.Version,
          Action,
          SourceID: source.ID,
          ID: selected,
          Name: Action === 'destination' ? destination : name,
          Kind: kind,
          Definition: draft,
        });
      } catch (error) {
        throw parseAxiosError(error, 'Unable to save log settings');
      }
    },
    onSuccess: ({ config: next, pending }, action) => {
      client.setQueryData<Details>(['log-mappings', env.ID, 'detail'], {
        ...env,
        Config: next,
      });
      client.invalidateQueries(['log-mappings', 'inventory']);
      if (action === 'save') {
        const saved =
          next.Rules.find((r) => r.ID === selected) ||
          next.Rules[next.Rules.length - 1];
        select(saved.ID);
        setDraft(saved.Definition);
      }
      if (action === 'delete') {
        select('');
        setDraft(fresh());
        setDeleting(false);
      }
      if (action === 'destination') {
        setDraft({
          ...draft,
          DestinationID: next.Destinations[next.Destinations.length - 1].ID,
        });
        setDestination('');
      }
      if (action === 'template') {
        setDraft({
          ...draft,
          TemplateID: next.Templates[next.Templates.length - 1].ID,
        });
        setName('');
      }
      client.invalidateQueries(['vector-collector', env.ID]);
      if (pending) return;
      notifySuccess(
        'Log settings saved',
        action === 'template'
          ? 'Save the rule to use this template.'
          : action === 'start'
            ? 'Continuous export requested. Check the reader status.'
            : action === 'stop'
              ? 'Stopping continuous export.'
              : 'Changes saved.'
      );
    },
  });
  return (
    <fieldset disabled={mutation.isLoading} className="min-w-0 space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h3>{source.Name} · Log export</h3>
          <span className="text-muted">
            {env.Name} ·{' '}
            {env.Offline
              ? 'Docker unavailable'
              : `${source.Containers.length} container${source.Containers.length === 1 ? '' : 's'}`}{' '}
            ·{' '}
            {current?.EnabledBy
              ? 'Archive enabled'
              : env.Managed
                ? 'Disabled in settings'
                : 'Archive off'}
          </span>
        </div>
        <Link
          data-cy="view-log-mappings"
          to="portainer.logMappings"
          params={{
            environmentId: env.ID,
            containerId: null,
            ruleId: null,
            search: null,
          }}
        >
          All log mappings
        </Link>
      </div>
      {(env.Managed || env.Agent) && (
        <p className={styles.estimate}>
          Continuous delivery runs on the Docker host. Manage Vector in Log
          mappings → Collectors.{' '}
          {env.SharedHost
            ? 'Host retention and Export now use the original local directory.'
            : 'Local replay and automatic Host cleanup are unavailable for this environment.'}
        </p>
      )}
      {checkStop && collector.data?.PendingStop && (
        <p role="alert">
          Pending stop. Wait for confirmation before editing or deleting export
          rules.
        </p>
      )}
      <SearchExport
        initialId={initialId}
        editLocked={editLocked}
        pendingStop={!!collector.data?.PendingStop}
        env={env}
        source={source}
        config={config}
        saved={(next) => {
          client.invalidateQueries(['vector-collector', env.ID]);
          client.setQueryData<Details>(['log-mappings', env.ID, 'detail'], {
            ...env,
            Config: next,
          });
          client.invalidateQueries(['log-mappings', 'inventory']);
        }}
      />
      {(env.Search || env.Elasticsearch) && <h4>Archive export</h4>}
      {current && savedRule && env.Global && (
        <HostExport
          editLocked={editLocked}
          managed={env.Managed || env.Agent}
          sharedHost={env.SharedHost}
          key={current.ID}
          rule={current}
          environmentId={env.ID}
          config={config}
          source={source}
          dirty={dirty}
          toggle={(action) => mutation.mutate(action)}
        />
      )}
      {current &&
        savedRule &&
        env.Global &&
        env.Managed &&
        !env.Edge &&
        collector.data?.ContainerID &&
        config.Destinations.some(
          (d) => d.ID === current.Definition.DestinationID && d.Kind === 'Host'
        ) && (
          <DailyFiles
            key={current.ID + ':' + current.Version}
            environmentId={env.ID}
            rule={current}
            source={source}
            dirty={dirty || !!editLocked}
          />
        )}
      {target?.Kind === 'Host' &&
        !env.Agent &&
        (!env.Managed || env.SharedHost) && (
          <div className="text-muted text-sm">
            Retention for {target.Name} ·{' '}
            {retention ? (
              <>
                Continuous{' '}
                {retention.ContinuousDays
                  ? retention.ContinuousDays + ' days'
                  : 'indefinitely'}{' '}
                · Export now{' '}
                {retention.ManualDays
                  ? retention.ManualDays + ' days'
                  : 'indefinitely'}
              </>
            ) : (
              'Automatic cleanup off'
            )}{' '}
            · Managed in Log mappings
          </div>
        )}
      {target?.Kind === 'S3' && (
        <p>
          {config.S3Bindings?.[target.ID]
            ? 'S3 · Gzip compression. Retention follows bucket Lifecycle settings.'
            : 'Draft only. A global administrator must link an approved bucket in Log mappings → S3 destinations.'}
        </p>
      )}
      {env.Global && (
        <details open={!destinations.length}>
          <summary className={styles.toggle}>
            Define an environment destination
          </summary>
          <div className="my-3 flex flex-wrap items-end gap-3">
            <label>
              Destination name
              <input
                className="form-control"
                value={destination}
                maxLength={48}
                placeholder="archive-prod"
                onChange={(e) => setDestination(e.target.value)}
              />
            </label>
            <label>
              Storage
              <select
                className="form-control"
                value={kind}
                onChange={(e) => setKind(e.target.value)}
              >
                <option>Host</option>
                <option>S3</option>
              </select>
            </label>
            <button
              type="button"
              className="btn btn-default"
              disabled={!destination.trim()}
              onClick={() => mutation.mutate('destination')}
            >
              Add destination
            </button>
          </div>
          <small>
            Host destinations use separate directories under the configured log
            volume. Link S3 destinations to approved buckets in Log mappings.
          </small>
        </details>
      )}
      {!destinations.length && (
        <p>
          Ask a global administrator to define a Host or S3 destination before
          saving an archive rule.
        </p>
      )}
      {selected && !current && (
        <p role="alert">This rule is unavailable. Select a different rule.</p>
      )}
      <div className="grid grid-cols-1 gap-3 md:grid-cols-3 xl:grid-cols-4">
        <label>
          Export rule
          <select
            className="form-control"
            value={selected}
            onChange={(e) => {
              const id = e.target.value;
              select(id);
              setDraft(rules.find((r) => r.ID === id)?.Definition || fresh());
              setDeleting(false);
            }}
          >
            <option value="">New rule</option>
            {rules.map((r) => (
              <option key={r.ID} value={r.ID}>
                {r.Definition.Service || source.Name} →{' '}
                {
                  config.Destinations.find(
                    (t) => t.ID === r.Definition.DestinationID
                  )?.Name
                }{' '}
                · v{r.Version}
              </option>
            ))}
          </select>
        </label>
        {source.StackID > 0 && (
          <label>
            Service
            <select
              className="form-control"
              value={draft.Service}
              onChange={(e) => setDraft({ ...draft, Service: e.target.value })}
            >
              <option value="">Entire stack</option>
              {source.Services.map((s) => (
                <option key={s}>{s}</option>
              ))}
            </select>
          </label>
        )}
        <label>
          Destination
          <select
            className="form-control"
            value={draft.DestinationID}
            onChange={(e) =>
              setDraft({ ...draft, DestinationID: e.target.value })
            }
          >
            <option value="">Choose destination</option>
            {destinations.map((t) => (
              <option key={t.ID} value={t.ID}>
                {t.Name} ({t.Kind})
              </option>
            ))}
          </select>
        </label>
        <label>
          Relative path
          <input
            className="form-control"
            maxLength={256}
            value={draft.Path}
            onChange={(e) => setDraft({ ...draft, Path: e.target.value })}
          />
        </label>
        <label>
          Stream
          <select
            className="form-control"
            value={draft.Stream}
            onChange={(e) => setDraft({ ...draft, Stream: e.target.value })}
          >
            <option value="both">stdout + stderr</option>
            <option>stdout</option>
            <option>stderr</option>
          </select>
        </label>
        <label>
          Input
          <select
            className="form-control"
            value={draft.Parser}
            onChange={(e) => setDraft({ ...draft, Parser: e.target.value })}
          >
            <option value="text">Plain text</option>
            <option value="json">JSON</option>
            <option value="postgres">PostgreSQL jsonlog</option>
            <option value="access">Nginx / Apache access</option>
          </select>
        </label>
        <label>
          Template
          <select
            className="form-control"
            value={draft.TemplateID}
            onChange={(e) => {
              const t = templates.find((x) => x.ID === e.target.value);
              if (t)
                setDraft({
                  ...draft,
                  TemplateID: t.ID,
                  Format: t.Format,
                  Parser:
                    t.ID === 'access' || t.ID === 'postgres'
                      ? t.ID
                      : t.ID === 'http' || t.ID === 'haproxy'
                        ? 'json'
                        : t.ID === 'raw-text'
                          ? 'text'
                          : draft.Parser,
                });
            }}
          >
            {templates.map((t) => (
              <option key={t.ID} value={t.ID}>
                {t.Name}
                {t.SourceID ? ' · custom' : ''}
              </option>
            ))}
          </select>
        </label>
        <label>
          Format
          <select
            className="form-control"
            value={format.Codec}
            onChange={(e) =>
              setDraft({
                ...draft,
                Format: changeCodec(format, e.target.value),
              })
            }
          >
            <option value="JSONL">JSON Lines</option>
            <option>CSV</option>
            <option>TSV</option>
            <option value="LOG">Raw text (.log)</option>
          </select>
        </label>
        {format.Codec === 'CSV' && (
          <label>
            Delimiter
            <select
              className="form-control"
              value={format.Separator}
              onChange={(e) =>
                setDraft({
                  ...draft,
                  Format: { ...format, Separator: e.target.value },
                })
              }
            >
              <option value=",">Comma</option>
              <option value=";">Semicolon</option>
              <option value="|">Pipe</option>
            </select>
          </label>
        )}
      </div>
      {invalidPath ? (
        <p role="alert">Use a relative path such as payments/access.</p>
      ) : (
        target && (
          <p className="text-muted break-all text-sm">
            {dirty ? 'Proposed path' : 'Saved path'} · env-{env.ID}/
            {target.Kind.toLowerCase()}-{target.ID}/
            {target.Kind === 'S3' ? 'continuous/' : ''}
            {source.StackID
              ? `stack-${source.StackID}`
              : source.ID.replace('/', '-')}
            /{draft.Path}/
            {source.StackID ? (draft.Service || '<service>') + '/' : ''}rule-
            {selected || 'new'}
            /v{(current?.Version || 0) + (dirty ? 1 : 0)}/….
            {format.Codec.toLowerCase()}
            {target.Kind === 'S3' ? '.gz' : ''}
          </p>
        )
      )}
      {format.Codec === 'LOG' && (
        <p className="text-muted text-sm">
          Choose one output field for the .log file.
          {target?.Kind === 'Host' &&
            ' Archive search uses hourly files because raw lines have no separate timestamp or container metadata.'}
        </p>
      )}
      {draft.Parser === 'access' && (
        <p className="text-muted text-sm">
          Use Common or Combined access logs beginning with an IP. Query
          parameters are excluded from app.path. Unrecognized lines are skipped.
        </p>
      )}
      {draft.Parser === 'postgres' && (
        <p className="text-muted text-sm">
          Use PostgreSQL jsonlog on Docker stdout with UTC timestamps. Only
          completed statements with duration and errors with statement text are
          eligible.
        </p>
      )}
      <FilterEditor
        filter={draft.Filter}
        text={draft.Parser === 'text'}
        access={draft.Parser === 'access'}
        postgres={draft.Parser === 'postgres'}
        change={(Filter) => setDraft({ ...draft, Filter })}
      />
      {target?.Kind === 'Host' && format.Codec !== 'LOG' && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          {searchFields === format.Fields ? (
            <span className="text-muted">
              Search new logs by time and container in Log mappings.
            </span>
          ) : (
            <>
              <span>
                {source.StackID
                  ? 'Save timestamp and container_id for archive search. Older logs may only identify a service or container name.'
                  : 'Save timestamp to filter new logs by time in Log mappings.'}
              </span>
              <button
                type="button"
                className="btn btn-default btn-sm"
                disabled={!!rawError || searchFields.length > 64}
                onClick={() =>
                  setDraft({
                    ...draft,
                    Format: { ...format, Fields: searchFields },
                  })
                }
              >
                Add search fields
              </button>
              {searchFields.length > 64 && (
                <small>Remove fields to stay within 64 rows.</small>
              )}
            </>
          )}
        </div>
      )}
      <FieldEditor
        key={[env.ID, source.ID, selected, draft.Service, draft.Stream].join(
          '/'
        )}
        parser={draft.Parser}
        templateId={draft.TemplateID}
        managed={!!env.Managed}
        changeParser={(Parser) => setDraft({ ...draft, Parser })}
        target={
          env.Global
            ? {
                environmentId: env.ID,
                sourceId: source.ID,
                stream: draft.Stream,
                replicas: source.Containers.filter(
                  (c) => !draft.Service || draft.Service === c.Service
                ),
              }
            : undefined
        }
        filter={draft.Filter}
        context={{
          environment: env.Name,
          stack: source.StackID ? source.Name : null,
          service: draft.Service || replica?.Service || null,
          container_name: replica?.Name ?? null,
          container_id: replica?.ID ?? null,
          stream: draft.Stream === 'stderr' ? 'stderr' : 'stdout',
        }}
        format={format}
        change={(Format) => setDraft({ ...draft, Format })}
        changeMapping={(Format, Filter) =>
          setDraft((prev) => ({ ...prev, Format, Filter }))
        }
        onRawErrorChange={setRawError}
        resetToken={resetToken}
      />
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="flex items-end gap-2">
          <label>
            New template name
            <input
              className="form-control"
              value={name}
              maxLength={48}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <button
            type="button"
            className="btn btn-default"
            disabled={!name.trim() || !!validate(format) || !!rawError}
            onClick={() => mutation.mutate('template')}
          >
            Save as template
          </button>
        </div>
        <div className="flex flex-wrap gap-2">
          {current && (
            <button
              type="button"
              className="btn btn-danger"
              disabled={!!current?.EnabledBy || editLocked}
              onClick={() =>
                deleting ? mutation.mutate('delete') : setDeleting(true)
              }
            >
              {deleting ? 'Confirm deletion' : 'Delete rule'}
            </button>
          )}
          {deleting && (
            <button
              type="button"
              className="btn btn-default"
              onClick={() => setDeleting(false)}
            >
              Cancel
            </button>
          )}
          {current?.Previous && (
            <button
              type="button"
              className="btn btn-default"
              onClick={() => {
                if (current.Previous) {
                  setDraft(current.Previous);
                  setResetToken((n) => n + 1);
                }
              }}
            >
              Load previous version
            </button>
          )}
          <button
            type="button"
            className="btn btn-default"
            onClick={() => {
              setDraft(current?.Definition || fresh());
              setResetToken((n) => n + 1);
            }}
          >
            Reset
          </button>
          <button
            type="button"
            className="btn btn-primary"
            disabled={
              editLocked ||
              !!current?.EnabledBy ||
              !!rawError ||
              !!validate(format) ||
              !!validateFilter(draft.Filter) ||
              !target ||
              invalidPath ||
              duplicate ||
              !!(selected && !current)
            }
            onClick={() => mutation.mutate('save')}
          >
            Save draft rule
          </button>
        </div>
      </div>
      {duplicate && (
        <div role="alert">
          A rule for this service and destination already exists. Select it
          under Export rule.
        </div>
      )}
      {mutation.data?.pending && (
        <RoutingProgress
          environmentId={env.ID}
          request={mutation.data.pending}
        />
      )}
      {mutation.isError && (
        <div role="alert" className="text-danger">
          {(mutation.error as Error).message} Reload to get the latest settings.
        </div>
      )}
    </fieldset>
  );
}
