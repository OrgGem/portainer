import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { ExternalLink, Search } from 'lucide-react';

import { logRuntime } from '@api/sdk.gen';

import { useId } from '@/react/hooks/useId';
import { parseAxiosError } from '@/portainer/services/axios/axios';

import { ElasticScope, validateSelection } from './ElasticScope';
import { initialElasticFormat, validateElasticFormat } from './elasticDocument';
import { FieldEditor } from './FieldEditor';
import { FilterEditor } from './FilterEditor';
import {
  Config,
  Details,
  Format,
  field,
  Source,
  Rule,
  LogFilter,
  validateFilter,
} from './format';
import styles from './Logs.module.css';
import { changeMapping, RoutingProgress } from './routing';

interface SearchDraft {
  parser: string;
  filter?: LogFilter;
  format?: Format;
  containerIDs?: string[];
}

interface SearchProps {
  initialId?: string;
  env: Details;
  source: Source;
  config: Config;
  saved: (c: Config) => void;
  editLocked?: boolean;
  pendingStop?: boolean;
}

export function SearchExport(props: SearchProps) {
  const { env, source, config, saved, editLocked, pendingStop, initialId } =
    props;
  return (
    <>
      {(['Loki', 'Elasticsearch'] as const).map((kind) => (
        <SearchPanel
          key={
            kind +
            '/' +
            (kind === 'Loki' ? env.Search?.Binding : env.Elasticsearch?.Binding)
          }
          kind={kind}
          initialId={initialId}
          env={env}
          source={source}
          config={config}
          saved={saved}
          editLocked={editLocked}
          pendingStop={pendingStop}
        />
      ))}
    </>
  );
}

function SearchPanel({
  kind,
  initialId,
  env,
  source,
  config,
  saved,
  editLocked,
  pendingStop,
}: SearchProps & { kind: 'Loki' | 'Elasticsearch' }) {
  const elastic = kind === 'Elasticsearch';
  const target = elastic ? env.Elasticsearch : env.Search;
  const title = elastic ? 'Elasticsearch indexing' : 'Live log search';
  const rules = config.Rules.filter(
    (r) =>
      r.SourceID === source.ID &&
      config.SearchBindings?.[r.Definition.DestinationID] &&
      (config.Destinations.find((d) => d.ID === r.Definition.DestinationID)
        ?.Kind ===
        'Elasticsearch') ===
        elastic
  );
  const initial = rules.find((r) => r.ID === initialId) ?? rules[0];
  const [service, setService] = useState(initial?.Definition.Service || '');
  const selected = rules.find(
    (r) =>
      r.Definition.Service === service &&
      config.SearchBindings?.[r.Definition.DestinationID] === target?.Binding
  )?.Definition;
  const [draft, setDraft] = useState<SearchDraft>();
  const [rawError, setRawError] = useState('');
  const filterSourceId = useId();
  const state: SearchDraft = draft ?? {
    parser: selected?.Parser ?? 'auto',
    filter: selected?.Filter,
    format:
      elastic && selected?.Format.Fields?.length ? selected.Format : undefined,
    containerIDs:
      elastic && selected?.ContainerIDs?.length
        ? selected.ContainerIDs
        : undefined,
  };
  const { parser, filter, format, containerIDs } = state;

  function changeParser(next: string, nextFilter = filter) {
    const needsMapping = next === 'text' || next === 'access';
    setDraft({
      ...state,
      parser: next,
      filter: nextFilter,
      format: needsMapping && !format ? initialElasticFormat(next) : format,
    });
  }

  const archives = config.Rules.filter(
    (r) =>
      r.SourceID === source.ID &&
      !config.SearchBindings?.[r.Definition.DestinationID] &&
      (r.Definition.Service === service || !r.Definition.Service)
  );
  const copies = archives.filter(
    (r) =>
      r.Definition.Filter &&
      (elastic || ['json', 'postgres'].includes(r.Definition.Parser))
  );
  const available = source.Containers.filter(
    (c) => !service || c.Service === service
  );
  const replicas = containerIDs
    ? available.filter((c) => containerIDs.includes(c.ID))
    : available;
  const replica = replicas[0];
  const active = rules.some(
    (r) => r.Definition.Service === service && r.EnabledBy
  );
  const conflict = rules.some(
    (r) =>
      r.EnabledBy &&
      r.Definition.Service !== service &&
      (!service || !r.Definition.Service) &&
      (filter ||
        r.Definition.Filter ||
        format ||
        r.Definition.Format.Fields?.length ||
        containerIDs ||
        r.Definition.ContainerIDs?.length)
  );
  const update = useMutation({
    mutationKey: ['log-mappings', kind, env.ID, source.ID],
    mutationFn: async ({ action, id }: { action: string; id?: string }) => {
      try {
        return await changeMapping(env.ID, {
          Version: config.Version,
          SourceID: source.ID,
          Action: action,
          ID: id,
          Binding: target?.Binding,
          Kind: elastic && action === 'start-search' ? kind : undefined,
          Definition:
            action === 'start-search'
              ? {
                  Service: service,
                  Parser: parser,
                  Filter: filter,
                  Format: format,
                  ContainerIDs: containerIDs,
                }
              : undefined,
        });
      } catch (e) {
        throw parseAxiosError(e, `Cannot update ${kind} export`);
      }
    },
    onSuccess: ({ config: next }, { action }) => {
      if (action === 'start-search') setDraft(undefined);
      saved(next);
    },
  });
  if (!target && !rules.length) {
    return elastic && env.Global ? (
      <p className="text-muted text-sm">
        To send container logs to Elasticsearch, set up a connection in Log
        mappings → Elasticsearch.
      </p>
    ) : null;
  }
  return (
    <section aria-label={title} className={styles.retention}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Search size={16} aria-hidden="true" />
          <strong>{title}</strong>
          <span className={styles.badge}>
            {target?.Name || 'Target unavailable'}
          </span>
        </div>
        {!elastic && source.GrafanaURL && (
          <a
            className="inline-flex items-center gap-1"
            href={source.GrafanaURL}
            target="_blank"
            rel="noopener noreferrer"
          >
            Open in Grafana <ExternalLink size={14} aria-hidden="true" />
          </a>
        )}
      </div>
      <p className="text-muted text-sm">
        Send new stdout and stderr events to {kind}. Search filters are
        independent of archive rules.
      </p>
      {env.Global && target && (
        <fieldset disabled={update.isLoading} className="min-w-0 space-y-3">
          <div className="flex flex-wrap items-end gap-3">
            {!!source.StackID && (
              <label>
                {elastic ? 'Elasticsearch scope' : 'Search scope'}
                <select
                  className="form-control"
                  value={service}
                  onChange={(e) => {
                    setService(e.target.value);
                    setDraft(undefined);
                    update.reset();
                  }}
                >
                  <option value="">Entire stack</option>
                  {source.Services.map((s) => (
                    <option key={s}>{s}</option>
                  ))}
                </select>
              </label>
            )}
            <label>
              {kind} input
              <select
                className="form-control"
                value={parser}
                disabled={active}
                onChange={(e) => changeParser(e.target.value)}
              >
                <option value="auto" disabled={!!filter || !!format}>
                  Automatic (text and JSON)
                </option>
                {elastic && <option value="text">Plain text</option>}
                <option value="json">JSON</option>
                {elastic && (
                  <option value="access">Nginx / Apache access</option>
                )}
                <option value="postgres">PostgreSQL jsonlog</option>
              </select>
            </label>
            {elastic && (
              <label>
                Elasticsearch document
                <select
                  className="form-control"
                  value={format ? 'custom' : 'standard'}
                  disabled={active}
                  onChange={(e) => {
                    if (e.target.value === 'custom') {
                      const next = parser === 'auto' ? 'text' : parser;
                      setDraft({
                        ...state,
                        parser: next,
                        format: initialElasticFormat(next),
                      });
                    } else {
                      setDraft({
                        ...state,
                        parser: ['text', 'access'].includes(parser)
                          ? 'auto'
                          : parser,
                        format: undefined,
                      });
                    }
                  }}
                >
                  <option
                    value="standard"
                    disabled={!!filter && ['text', 'access'].includes(parser)}
                  >
                    Standard document
                  </option>
                  <option value="custom">Custom fields</option>
                </select>
              </label>
            )}
            {!active &&
              copies.map((r) => (
                <button
                  key={r.ID}
                  type="button"
                  className="btn btn-default btn-sm"
                  disabled={!!rawError}
                  onClick={() =>
                    changeParser(r.Definition.Parser, r.Definition.Filter)
                  }
                >
                  Copy filter from{' '}
                  {
                    config.Destinations.find(
                      (d) => d.ID === r.Definition.DestinationID
                    )?.Name
                  }{' '}
                  · {r.Definition.Path}
                </button>
              ))}
          </div>
          {elastic && !active && !!source.StackID && (
            <ElasticScope
              available={available}
              selected={containerIDs}
              change={(ids) => setDraft({ ...state, containerIDs: ids })}
            />
          )}
          {parser === 'postgres' && !format && (
            <p className="text-muted text-sm">
              Sends SQL text, database, role, application name and statement
              outcome. Use only with approved data.
            </p>
          )}
          {elastic && !active && !format && (
            <p className="text-muted text-sm">
              The standard document includes the message and Docker metadata.
              Choose Custom fields to rename fields, set types and preview the
              indexed document.
            </p>
          )}
          {!active && parser !== 'auto' && (
            <FilterEditor
              searchTarget={kind}
              sourceListId={format ? filterSourceId : undefined}
              filter={filter}
              postgres={parser === 'postgres'}
              access={parser === 'access'}
              text={parser === 'text'}
              change={(next) => setDraft({ ...state, filter: next })}
            />
          )}
          {!active && format && (
            <>
              <div className="flex flex-wrap items-center gap-2">
                <strong>Elasticsearch field mapping</strong>
                {parser !== 'access' &&
                  !format.Fields.some(
                    (f) => f.Enabled && f.Source === 'message'
                  ) && (
                    <button
                      type="button"
                      className="btn btn-default btn-sm"
                      disabled={!!rawError || format.Fields.length >= 64}
                      onClick={() =>
                        setDraft({
                          ...state,
                          format: {
                            ...format,
                            Fields: [...format.Fields, field('message')],
                          },
                        })
                      }
                    >
                      Add message
                    </button>
                  )}
                {archives.map(({ Definition: rule, ID }) => (
                  <button
                    key={ID}
                    type="button"
                    className="btn btn-default btn-sm"
                    disabled={!!rawError}
                    onClick={() =>
                      setDraft({
                        ...state,
                        parser: rule.Parser,
                        format: {
                          Codec: 'JSONL',
                          Separator: ',',
                          Fields: rule.Format.Fields,
                        },
                        filter: rule.Filter,
                      })
                    }
                  >
                    Copy mapping and filter from{' '}
                    {
                      config.Destinations.find(
                        (d) => d.ID === rule.DestinationID
                      )?.Name
                    }{' '}
                    · {rule.Path}
                  </button>
                ))}
              </div>
              <p className="text-muted text-sm">
                Only enabled fields and Docker metadata are indexed. Use the
                types defined in your Elasticsearch index template.
              </p>
              <FieldEditor
                key={[service, ...(containerIDs ?? ['all'])].join('/')}
                elastic={{ environmentId: env.ID, stackId: source.StackID }}
                parser={parser}
                format={format}
                filter={filter}
                filterSourceId={filterSourceId}
                managed
                target={{
                  environmentId: env.ID,
                  sourceId: source.ID,
                  stream: 'both',
                  replicas,
                }}
                context={{
                  environment: env.Name,
                  stack: source.StackID ? source.Name : null,
                  service: service || replica?.Service || null,
                  container_name: replica?.Name ?? null,
                  container_id: replica?.ID ?? null,
                  stream: 'stdout',
                }}
                changeParser={changeParser}
                change={(next) => setDraft({ ...state, format: next })}
                changeMapping={(next, nextFilter) =>
                  setDraft({ ...state, format: next, filter: nextFilter })
                }
                onRawErrorChange={setRawError}
              />
            </>
          )}
          {conflict && (
            <div role="alert">
              Stop overlapping stack or service {kind} exports first.
            </div>
          )}
          {!active && (
            <div className="flex flex-wrap items-center gap-3">
              <button
                type="button"
                className="btn btn-primary"
                disabled={
                  editLocked ||
                  env.Offline ||
                  !!validateFilter(filter) ||
                  !!validateSelection(available, containerIDs) ||
                  !!rawError ||
                  (!!format && !!validateElasticFormat(format)) ||
                  conflict
                }
                onClick={() => update.mutate({ action: 'start-search' })}
              >
                Start sending to {kind}
              </button>
              {!filter && (
                <span className="text-muted text-sm">
                  No filter · all eligible events in scope
                </span>
              )}
            </div>
          )}
        </fieldset>
      )}
      {rules.map((r) => (
        <div className="space-y-1" key={r.ID}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>
              {r.Definition.Service ||
                (source.StackID ? 'Entire stack' : source.Name)}{' '}
              ·{' '}
              {config.SearchBindings?.[r.Definition.DestinationID] !==
              target?.Binding
                ? 'Unlinked'
                : r.EnabledBy
                  ? 'Enabled'
                  : env.Managed
                    ? 'Disabled in settings'
                    : 'Stopped'}
            </span>
            {env.Global && (
              <button
                type="button"
                className="btn btn-default btn-sm"
                disabled={update.isLoading || (!r.EnabledBy && editLocked)}
                onClick={() =>
                  update.mutate({
                    action: r.EnabledBy ? 'stop' : 'delete',
                    id: r.ID,
                  })
                }
              >
                {r.EnabledBy ? `Stop ${kind} export` : 'Remove stopped rule'}
              </button>
            )}
          </div>
          {elastic && !!r.Definition.ContainerIDs?.length && (
            <div className="flex flex-wrap items-center gap-2 text-sm">
              Selected containers
              {r.Definition.ContainerIDs.map((id) => (
                <code key={id}>
                  {source.Containers.find((c) => c.ID === id)?.Name ||
                    'Unavailable'}{' '}
                  · {id.slice(0, 12)}
                </code>
              ))}
            </div>
          )}
          {elastic && !!r.Definition.Format.Fields?.length && (
            <div className="flex flex-wrap items-center gap-2 text-sm">
              Indexed fields
              {r.Definition.Format.Fields.filter((f) => f.Enabled).map((f) => (
                <code key={f.Name} className="break-all">
                  {f.Source} → {f.Name} ({f.Type})
                </code>
              ))}
            </div>
          )}
          {r.Definition.Filter && (
            <div className="text-sm">
              <strong>
                {r.Definition.Filter.Mode === 'AND' ? 'Match all' : 'Match any'}{' '}
                ·{' '}
                {r.Definition.Parser === 'postgres'
                  ? 'PostgreSQL jsonlog'
                  : r.Definition.Parser === 'text'
                    ? 'Plain text'
                    : r.Definition.Parser === 'access'
                      ? 'Nginx / Apache access'
                      : 'JSON'}
              </strong>
              <div className="mt-2 flex flex-wrap gap-2">
                {r.Definition.Filter.Conditions.map((c, i) => (
                  <code className="break-all" key={i}>
                    {c.Source} {c.Operator} {c.Value}
                  </code>
                ))}
              </div>
            </div>
          )}
          {env.Global &&
            (!!r.EnabledBy || (env.Managed && pendingStop !== false)) && (
              <SearchStatus kind={kind} environmentId={env.ID} rule={r} />
            )}
        </div>
      ))}
      {update.data?.pending && (
        <RoutingProgress environmentId={env.ID} request={update.data.pending} />
      )}
      {update.isError && (
        <p role="alert">
          {kind} export failed. {(update.error as Error).message}
        </p>
      )}
    </section>
  );
}

interface Status {
  Agent?: boolean;
  Managed?: boolean;
  SyncState?: string;
  PendingStop?: boolean;
  Readers: number;
  Suspended: boolean;
  VectorRunning: boolean;
  Live: {
    Rows: number;
    Filtered?: number;
    Dropped: number;
    LastActivity: number;
    Problem?: string;
  };
}
function SearchStatus({
  kind,
  environmentId,
  rule,
}: {
  kind: string;
  environmentId: number;
  rule: Rule;
}) {
  const result = useQuery({
    queryKey: ['log-runtime', environmentId, rule.ID, kind],
    queryFn: async () =>
      (await logRuntime({ query: { environmentId, ruleId: rule.ID } }))
        .data as Status,
    refetchInterval: 4000,
    retry: false,
    cacheTime: 0,
  });
  if (result.isError) return <div role="alert">{kind} status unavailable</div>;
  const status = result.data;
  if (!status) return null;
  if (!rule.EnabledBy && !status.PendingStop) return null;
  if (status.Agent || status.Managed)
    return (
      <div className="text-sm">
        {status.PendingStop
          ? 'Pending stop. Previous rules may still export logs.'
          : status.SyncState && status.SyncState !== 'Synced'
            ? status.SyncState
            : status.Suspended
              ? 'Waiting for a verified replica and the Docker collector'
              : 'Vector running on Docker host'}{' '}
        · {status.Readers} active replica routes · Delivery unknown
        {status.Live.Problem && <div role="alert">{status.Live.Problem}</div>}
      </div>
    );
  return (
    <div className="text-sm">
      {status.Suspended ? (
        <div role="alert">
          Export suspended. Check the approved target and administrator access.
        </div>
      ) : (
        <div>
          {status.VectorRunning ? 'Vector running' : 'Waiting for Vector'} ·{' '}
          {status.Readers} reader{status.Readers === 1 ? '' : 's'} ·{' '}
          {status.Live.Rows} rows sent to Vector · {status.Live.Filtered ?? 0}{' '}
          filtered · {status.Live.Dropped} skipped
        </div>
      )}
      {!!status.Live.LastActivity && (
        <div className="text-muted">
          Last activity ·{' '}
          {new Date(status.Live.LastActivity * 1000).toLocaleString()}
        </div>
      )}
      {status.Live.Problem && <div role="alert">{status.Live.Problem}</div>}
    </div>
  );
}
