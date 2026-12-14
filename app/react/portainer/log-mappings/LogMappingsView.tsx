import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useCurrentStateAndParams } from '@uirouter/react';

import { logMappings } from '@api/sdk.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';

import { Link } from '@@/Link';
import { PageHeader } from '@@/PageHeader';
import { Widget, WidgetBody } from '@@/Widget';

import styles from './Logs.module.css';
import { mappingInventory, Row, presets } from './format';
import { CollectorPanel } from './CollectorPanel';
import { S3Panel } from './S3Panel';
import { RetentionPanel } from './RetentionPanel';
import { LogEditor } from './LogEditor';
import { changeMapping } from './routing';

const empty = {
  environmentId: '',
  q: '',
  kind: '',
  codec: '',
  status: '',
  template: '',
};

export function LogMappingsView() {
  const { params } = useCurrentStateAndParams();
  const paramEnv = String(params.environmentId || '');
  const paramSearch = String(params.search || '');
  const paramKey = `${paramEnv}\0${paramSearch}`;
  const editorEnvId = Number(params.environmentId);
  const [syncedKey, setSyncedKey] = useState(paramKey);
  const [filters, setFilters] = useState({
    ...empty,
    environmentId: paramEnv,
    q: paramSearch,
  });
  const [applied, apply] = useState(filters);
  const [offset, setOffset] = useState(0);
  if (syncedKey !== paramKey) {
    const next = { ...empty, environmentId: paramEnv, q: paramSearch };
    setSyncedKey(paramKey);
    setFilters(next);
    apply(next);
    setOffset(0);
  }
  const [collectors, setCollectors] = useState(false);
  const [retention, setRetention] = useState(false);
  const [s3, setS3] = useState(false);
  const [library, setLibrary] = useState(false);
  const query = useQuery({
    queryKey: ['log-mappings', 'inventory', applied, offset],
    queryFn: async () =>
      mappingInventory(
        (
          await logMappings({
            query: {
              ...applied,
              environmentId: Number(applied.environmentId) || undefined,
              offset,
            },
          })
        ).data
      ),
    refetchInterval: (data) =>
      data?.Items.some(
        (r) =>
          r.Status === 'Pending stop' ||
          r.SyncState === 'Pending' ||
          r.Status === 'Mapping outdated'
      )
        ? 30000
        : false,
    retry: false,
    cacheTime: 0,
  });
  function search(next: typeof filters) {
    setFilters(next);
    apply(next);
    setOffset(0);
  }
  const data = query.data;
  const eligible =
    data?.Environments.filter(
      (e) => e.CollectorEligible || e.Agent || e.Managed
    ) || [];
  const local =
    data?.Environments.filter(
      (e) => !e.Agent && (!e.Managed || e.SharedHost)
    ) || [];
  const templates = [...presets, ...(data?.Templates || [])];
  return (
    <>
      <PageHeader title="Log mappings" breadcrumbs={['Log mappings']} />
      {params.containerId &&
        Number.isInteger(editorEnvId) &&
        editorEnvId > 0 && (
          <Widget>
            <WidgetBody>
              <LogEditor
                environmentId={editorEnvId}
                containerId={String(params.containerId)}
              />
            </WidgetBody>
          </Widget>
        )}
      <Widget>
        <WidgetBody>
          <div className="space-y-5">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <h3>Log export rules</h3>
                <p>
                  Archive logs on the host or Amazon S3. Send live application
                  logs to Loki or Elasticsearch.
                </p>
              </div>
              <div className="flex flex-wrap gap-2">
                {data?.Global && eligible.length > 0 && (
                  <button
                    type="button"
                    className="btn btn-default"
                    aria-expanded={collectors}
                    onClick={() => {
                      setCollectors(!collectors);
                      setLibrary(false);
                      setS3(false);
                      setRetention(false);
                    }}
                  >
                    Collectors
                  </button>
                )}
                {data?.Global && (
                  <button
                    type="button"
                    className="btn btn-default"
                    aria-expanded={s3}
                    onClick={() => {
                      setCollectors(false);
                      setS3(!s3);
                      setRetention(false);
                      setLibrary(false);
                    }}
                  >
                    S3 destinations
                  </button>
                )}
                {data?.Global && (
                  <button
                    type="button"
                    className="btn btn-default"
                    aria-expanded={retention}
                    onClick={() => {
                      setS3(false);
                      setCollectors(false);
                      setRetention(!retention);
                      setLibrary(false);
                    }}
                  >
                    Retention
                  </button>
                )}
                <button
                  className="btn btn-default"
                  type="button"
                  aria-expanded={library}
                  onClick={() => {
                    setS3(false);
                    setCollectors(false);
                    setLibrary(!library);
                    setRetention(false);
                  }}
                >
                  Templates · {templates.length}
                </button>
              </div>
            </div>
            {collectors && data?.Global && eligible.length > 0 && (
              <CollectorPanel
                key={applied.environmentId}
                environments={eligible}
                initial={applied.environmentId}
              />
            )}
            {s3 && data?.Global && (
              <S3Panel
                key={applied.environmentId}
                environments={data.Environments}
                initial={applied.environmentId}
              />
            )}
            {retention &&
              data?.Global &&
              (eligible.some(
                (e) =>
                  (e.Agent || (e.Managed && !e.SharedHost)) &&
                  String(e.ID) === applied.environmentId
              ) || !local.length ? (
                <p role="status">
                  Automatic Host retention is available on local Docker
                  environments using the original Host directory. Manage disk
                  usage on the collector host and use bucket Lifecycle for S3.
                </p>
              ) : (
                <RetentionPanel
                  key={applied.environmentId}
                  environments={local}
                  initial={applied.environmentId}
                />
              ))}
            {library && (
              <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
                {templates.map((t) => (
                  <div
                    className="space-y-2 rounded-lg border border-solid border-gray-4 p-4"
                    key={t.ID}
                  >
                    <strong>
                      {t.Name} · {t.Format.Codec}
                    </strong>
                    <p className="break-words text-sm">
                      {t.Format.Fields.filter((f) => f.Enabled)
                        .map((f) => f.Name)
                        .join(' · ')}
                    </p>
                    <button
                      className="btn btn-default btn-sm"
                      type="button"
                      onClick={() => {
                        search({ ...empty, template: t.ID });
                        setLibrary(false);
                      }}
                    >
                      Show rules
                    </button>
                  </div>
                ))}
              </div>
            )}
            <form
              onSubmit={(e) => {
                e.preventDefault();
                search(filters);
              }}
              className="flex flex-wrap items-end gap-3"
            >
              <label className="flex-1">
                Search
                <input
                  className="form-control min-w-[180px]"
                  type="search"
                  placeholder="Stack, container, destination, path"
                  value={filters.q}
                  onChange={(e) =>
                    setFilters({ ...filters, q: e.target.value })
                  }
                />
              </label>
              <label>
                Environment
                <select
                  className="form-control"
                  value={filters.environmentId}
                  onChange={(e) =>
                    setFilters({ ...filters, environmentId: e.target.value })
                  }
                >
                  <option value="">All environments</option>
                  {data?.Environments.map((env) => (
                    <option key={env.ID} value={env.ID}>
                      {env.Name}
                    </option>
                  ))}
                </select>
              </label>
              {(
                [
                  {
                    key: 'kind',
                    label: 'Storage',
                    values: ['Host', 'S3', 'Loki', 'Elasticsearch'],
                  },
                  {
                    key: 'codec',
                    label: 'Format',
                    values: ['JSONL', 'CSV', 'TSV'],
                  },
                  {
                    key: 'status',
                    label: 'Status',
                    values: [
                      'Draft',
                      'Enabled',
                      'No replicas',
                      'Source unavailable',
                      'Mapping outdated',
                      'Missing source',
                      'Unverified',
                      'Unlinked',
                      'Stopped',
                      'Pending stop',
                    ],
                  },
                ] as const
              ).map((f) => (
                <label key={f.key}>
                  {f.label}
                  <select
                    className="form-control"
                    value={filters[f.key]}
                    onChange={(e) =>
                      setFilters({ ...filters, [f.key]: e.target.value })
                    }
                  >
                    <option value="">All</option>
                    {f.values.map((v) => (
                      <option key={v}>{v}</option>
                    ))}
                  </select>
                </label>
              ))}
              <button type="submit" className="btn btn-primary">
                Apply filters
              </button>
              <button
                type="button"
                className="btn btn-default"
                onClick={() => search(empty)}
              >
                Clear
              </button>
            </form>
            {applied.template && (
              <div>
                Template filter ·{' '}
                {templates.find((t) => t.ID === applied.template)?.Name ||
                  applied.template}
              </div>
            )}
            {query.isLoading && <p>Loading mappings…</p>}
            {query.isError && <p role="alert">Unable to load log mappings.</p>}
            {data && (
              <>
                <div
                  className="flex flex-wrap items-center gap-4"
                  aria-live="polite"
                >
                  <strong>
                    {data.Total} rule{data.Total === 1 ? '' : 's'}
                  </strong>
                  <span>
                    {data.ContainerCount} distinct container
                    {data.ContainerCount === 1 ? '' : 's'}
                  </span>
                  <button
                    className="btn btn-default btn-sm"
                    type="button"
                    onClick={() => query.refetch()}
                  >
                    Refresh
                  </button>
                </div>
                <div className="overflow-x-auto">
                  <table
                    className="table-hover table"
                    aria-label="Log mappings"
                  >
                    <thead>
                      <tr>
                        {[
                          'Environment',
                          'Source / Service',
                          'Containers',
                          'Destination / Path',
                          'Format / Template',
                          'Status',
                        ].map((label) => (
                          <th key={label}>{label}</th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {data.Items.map((row) => (
                        <tr key={row.ID}>
                          <td>{row.Environment.Name}</td>
                          <td>
                            <SourceLink row={row} />
                            <div className="text-muted">
                              {row.Service ||
                                (row.StackID ? 'Entire stack' : 'Standalone')}
                            </div>
                          </td>
                          <td>
                            {row.Containers.length ? (
                              <details>
                                <summary className={styles.toggle}>
                                  {row.Containers.length} container
                                  {row.Containers.length === 1 ? '' : 's'}
                                </summary>
                                {row.Containers.map((c) => (
                                  <div className="mt-2" key={c.ID}>
                                    <Link
                                      data-cy="mapped-container-logs"
                                      to="docker.containers.container.logs"
                                      params={{
                                        endpointId: row.Environment.ID,
                                        id: c.ID,
                                      }}
                                    >
                                      {c.Name}
                                    </Link>
                                    <div>
                                      <button
                                        className="btn btn-link btn-xs"
                                        type="button"
                                        onClick={() =>
                                          search({
                                            ...empty,
                                            environmentId: String(
                                              row.Environment.ID
                                            ),
                                            q: c.ID,
                                          })
                                        }
                                      >
                                        All rules for {c.ID.slice(0, 12)}
                                      </button>
                                    </div>
                                  </div>
                                ))}
                              </details>
                            ) : (
                              '—'
                            )}
                          </td>
                          <td>
                            {row.Kind} · {row.Destination}
                            <div className="text-muted break-all">
                              {row.Path}
                            </div>
                          </td>
                          <td>
                            <span className={styles.badge}>{row.Codec}</span> ·
                            v{row.Version}
                            <div>
                              {
                                templates.find((t) => t.ID === row.TemplateID)
                                  ?.Name
                              }
                            </div>
                          </td>
                          <td>
                            <span className={styles.badge}>{row.Status}</span>
                            {row.Status === 'Source unavailable' && (
                              <div className="text-sm">
                                No matching container is running.
                              </div>
                            )}
                            {row.Status === 'Mapping outdated' && (
                              <div className="text-sm">
                                Running replicas differ from the last confirmed
                                Vector routes. Check collector sync and
                                capacity.
                              </div>
                            )}
                            {row.SyncState && (
                              <div className="text-sm">
                                Configuration {row.SyncState} · Delivery unknown
                              </div>
                            )}
                            {data.Global &&
                              (row.Status === 'Missing source' ||
                                (row.Enabled &&
                                  [
                                    'No replicas',
                                    'Source unavailable',
                                    'Mapping outdated',
                                    'Unverified',
                                    'Unlinked',
                                  ].includes(row.Status))) && (
                                <MissingSourceAction row={row} />
                              )}
                            {!!row.ConditionCount && (
                              <div className="text-muted text-sm">
                                {row.ConditionCount === 1
                                  ? '1 condition'
                                  : `${row.ConditionCount} conditions · ${row.FilterMode}`}
                              </div>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                {!data.Items.length && (
                  <p>
                    {data.Environments.length
                      ? 'No matching rules. Create a draft from a stack or container.'
                      : 'No accessible Docker environments. Administrator access is required.'}
                  </p>
                )}
                {(data.Total > 25 || offset > 0) && (
                  <div className="flex items-center gap-3">
                    <button
                      type="button"
                      className="btn btn-default"
                      disabled={!offset}
                      onClick={() => setOffset(offset - 25)}
                    >
                      Previous
                    </button>{' '}
                    Page {offset / 25 + 1}
                    <button
                      type="button"
                      className="btn btn-default"
                      disabled={offset + 25 >= data.Total}
                      onClick={() => setOffset(offset + 25)}
                    >
                      Next
                    </button>
                  </div>
                )}
              </>
            )}
          </div>
        </WidgetBody>
      </Widget>
    </>
  );
}
function SourceLink({ row }: { row: Row }) {
  if (row.StackID)
    return (
      <Link
        data-cy="mapped-stack"
        to="docker.stacks.stack"
        params={{
          endpointId: row.Environment.ID,
          name: row.Name,
          id: row.StackID,
          type: 2,
          regular: true,
          external: false,
          orphaned: false,
          tab: 'log-export',
          ruleId: row.ID,
        }}
      >
        {row.Name}
      </Link>
    );
  if (!row.Containers.length) return <span>{row.Name}</span>;
  return (
    <Link
      data-cy="mapped-standalone-container"
      to="portainer.logMappings"
      params={{
        environmentId: row.Environment.ID,
        containerId: row.Containers[0].ID,
        ruleId: row.ID,
        search: row.Containers[0].ID,
      }}
    >
      {row.Name}
    </Link>
  );
}

function MissingSourceAction({ row }: { row: Row }) {
  const client = useQueryClient();
  const [confirm, setConfirm] = useState(false);
  const action = row.Enabled ? 'stop' : 'delete';
  const change = useMutation({
    mutationFn: async () => {
      try {
        await changeMapping(row.Environment.ID, {
          Action: action,
          Version: row.ConfigVersion,
          SourceID: row.SourceID,
          ID: row.ID,
        });
      } catch (error) {
        throw parseAxiosError(error, 'Unable to update rule');
      }
    },
    onSuccess: () => {
      setConfirm(false);
    },
    onSettled: () => {
      client.invalidateQueries(['log-mappings']);
    },
  });
  return (
    <div>
      {confirm ? (
        <>
          <span>
            Confirm {action} for rule {row.ID}?
          </span>
          <button
            className="btn btn-danger btn-xs"
            type="button"
            disabled={change.isLoading}
            onClick={() => change.mutate()}
          >
            Confirm
          </button>
          <button
            className="btn btn-link btn-xs"
            type="button"
            disabled={change.isLoading}
            onClick={() => setConfirm(false)}
          >
            Cancel
          </button>
        </>
      ) : (
        <button
          className="btn btn-default btn-xs"
          type="button"
          onClick={() => setConfirm(true)}
        >
          {row.Enabled ? 'Stop rule' : 'Delete rule'}
        </button>
      )}
      {change.isError && <p role="alert">{(change.error as Error).message}</p>}
    </div>
  );
}
