import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { ExternalLink, Search } from 'lucide-react';

import { logRuntime } from '@api/sdk.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';

import { FilterEditor } from './FilterEditor';
import {
  Config,
  Details,
  Source,
  Rule,
  LogFilter,
  validateFilter,
} from './format';
import styles from './Logs.module.css';
import { changeMapping, RoutingProgress } from './routing';

interface SearchProps {
  env: Details;
  source: Source;
  config: Config;
  saved: (c: Config) => void;
  editLocked?: boolean;
  pendingStop?: boolean;
}

export function SearchExport(props: SearchProps) {
  const { env, source, config, saved, editLocked, pendingStop } = props;
  return (
    <>
      {(['Loki', 'Elasticsearch'] as const).map((kind) => (
        <SearchPanel
          key={kind}
          kind={kind}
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
  const [service, setService] = useState(rules[0]?.Definition.Service || '');
  const selected = rules.find(
    (r) =>
      r.Definition.Service === service &&
      config.SearchBindings?.[r.Definition.DestinationID] === target?.Binding
  );
  const [draft, setDraft] = useState<{ parser: string; filter?: LogFilter }>();
  const parser = draft?.parser ?? selected?.Definition.Parser ?? 'auto';
  const filter = draft ? draft.filter : selected?.Definition.Filter;
  const copies = config.Rules.filter(
    (r) =>
      r.SourceID === source.ID &&
      !config.SearchBindings?.[r.Definition.DestinationID] &&
      r.Definition.Filter &&
      r.Definition.Parser !== 'access' &&
      (r.Definition.Service === service || !r.Definition.Service)
  );
  const active = rules.some(
    (r) => r.Definition.Service === service && r.EnabledBy
  );
  const conflict = rules.some(
    (r) =>
      r.EnabledBy &&
      r.Definition.Service !== service &&
      (!service || !r.Definition.Service) &&
      (filter || r.Definition.Filter)
  );
  const update = useMutation({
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
              ? { Service: service, Parser: parser, Filter: filter }
              : undefined,
        });
      } catch (e) {
        throw parseAxiosError(e, `Cannot update ${kind} export`);
      }
    },
    onSuccess: ({ config: next }) => {
      setDraft(undefined);
      saved(next);
    },
  });
  if (!target && !rules.length) return null;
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
                onChange={(e) => setDraft({ parser: e.target.value, filter })}
              >
                <option value="auto" disabled={!!filter}>
                  Automatic (text and JSON)
                </option>
                <option value="json">JSON</option>
                <option value="postgres">PostgreSQL jsonlog</option>
              </select>
            </label>
            {!active &&
              copies.map((r) => (
                <button
                  key={r.ID}
                  type="button"
                  className="btn btn-default btn-sm"
                  onClick={() =>
                    setDraft({
                      parser: r.Definition.Parser,
                      filter: r.Definition.Filter,
                    })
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
          {parser === 'postgres' && (
            <p className="text-muted text-sm">
              Sends SQL text, database, role, application name and statement
              outcome. Use only with approved data.
            </p>
          )}
          {!active && parser !== 'auto' && (
            <FilterEditor
              searchTarget={kind}
              filter={filter}
              postgres={parser === 'postgres'}
              change={(next) => setDraft({ parser, filter: next })}
            />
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
          {r.Definition.Filter && (
            <div className="text-sm">
              <strong>
                {r.Definition.Filter.Mode === 'AND' ? 'Match all' : 'Match any'}{' '}
                ·{' '}
                {r.Definition.Parser === 'postgres'
                  ? 'PostgreSQL jsonlog'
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
      {update.isError && <p role="alert">{(update.error as Error).message}</p>}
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
