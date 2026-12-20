import { useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';

import { Environment } from './format';
import styles from './Logs.module.css';

const url = '/stacks/log-mappings/elasticsearch';

interface Connection {
  Version: number;
  Configured: boolean;
  Managed: boolean;
  Locked: boolean;
  Active: boolean;
  Name: string;
  Endpoint: string;
  IndexPrefix: string;
  APIKey: boolean;
}

export function ElasticsearchPanel({
  environments,
  initial,
}: {
  environments: Environment[];
  initial: string;
}) {
  const [selected, select] = useState(initial);
  const active =
    environments.find((e) => String(e.ID) === selected) ?? environments[0];
  if (!active) return <p>No accessible Docker environments.</p>;
  return (
    <section className={styles.retention} aria-label="Elasticsearch connection">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <strong>Elasticsearch connection</strong>
          <p className="text-muted text-sm">
            Set one Elasticsearch 8 destination for the Vector collector in this
            environment.
          </p>
        </div>
        <label>
          Environment for Elasticsearch
          <select
            className="form-control"
            value={active.ID}
            onChange={(e) => select(e.target.value)}
          >
            {environments.map((e) => (
              <option value={e.ID} key={e.ID}>
                {e.Name}
              </option>
            ))}
          </select>
        </label>
      </div>
      <ConnectionSettings key={active.ID} environmentId={active.ID} />
    </section>
  );
}

function ConnectionSettings({ environmentId }: { environmentId: number }) {
  const client = useQueryClient();
  const queryKey = ['log-elasticsearch', environmentId];
  const [savedVersion, setSavedVersion] = useState<number>();
  const query = useQuery({
    queryKey,
    queryFn: async () => {
      try {
        return (await axios.get<Connection>(url, { params: { environmentId } }))
          .data;
      } catch (err) {
        throw parseAxiosError(
          err,
          'Unable to load the Elasticsearch connection'
        );
      }
    },
    retry: false,
    cacheTime: 0,
    refetchOnWindowFocus: false,
  });
  const { data } = query;
  if (query.isError)
    return (
      <div role="alert">
        {(query.error as Error).message}{' '}
        <button
          type="button"
          className="btn btn-default btn-xs"
          onClick={() => query.refetch()}
        >
          Retry
        </button>
      </div>
    );
  if (!data) return <p role="status">Loading Elasticsearch connection…</p>;
  return (
    <>
      {savedVersion === data.Version && (
        <p role="status">
          {data.Configured
            ? 'Elasticsearch connection saved.'
            : 'Elasticsearch connection removed.'}
        </p>
      )}
      {!data.Managed && (
        <p>
          Install managed Vector or connect external Vector in Collectors. A
          collector using the original Host directory cannot send to
          Elasticsearch.
        </p>
      )}
      {data.Locked && (
        <p>
          Portainer Server manages this destination through{' '}
          <code>PORTAINER_LOG_EXPORT_ELASTICSEARCH_TARGETS</code>.
        </p>
      )}
      {data.Active && !data.Locked && (
        <p>
          Stop all Elasticsearch exports in this environment before changing the
          connection.
        </p>
      )}
      {(data.Managed || data.Configured) && (
        <ConnectionEditor
          key={data.Version}
          environmentId={environmentId}
          current={data}
          refresh={() => query.refetch()}
          resetStatus={() => setSavedVersion(undefined)}
          saved={(next) => {
            setSavedVersion(next.Version);
            client.setQueryData(queryKey, next);
            client.invalidateQueries(['log-mappings']);
          }}
        />
      )}
      {data.Configured && (
        <p>
          Open a stack or container → Log export → Elasticsearch indexing to
          choose containers, map fields and start sending logs.
        </p>
      )}
    </>
  );
}

function validEndpoint(value: string) {
  try {
    const endpoint = new URL(value);
    return (
      value.startsWith('https://') &&
      !/[\s?#$%{}@\\]/.test(value) &&
      !/^(?:localhost|127\..*|\[::1\])$/.test(endpoint.hostname) &&
      /^(\/[A-Za-z0-9_-]+)*$/.test(
        endpoint.pathname === '/' ? '' : endpoint.pathname
      )
    );
  } catch {
    return false;
  }
}

function ConnectionEditor({
  environmentId,
  current,
  saved,
  refresh,
  resetStatus,
}: {
  environmentId: number;
  current: Connection;
  saved: (next: Connection) => void;
  refresh: () => void;
  resetStatus: () => void;
}) {
  const [name, setName] = useState(current.Name);
  const [endpoint, setEndpoint] = useState(current.Endpoint);
  const [prefix, setPrefix] = useState(current.IndexPrefix);
  const [apiKey, setApiKey] = useState(!current.Configured || current.APIKey);
  const [hasKey, setHasKey] = useState(false);
  const keyInput = useRef<HTMLInputElement>(null);
  const [removing, setRemoving] = useState(false);
  const editable = current.Managed && !current.Locked && !current.Active;
  const target = {
    Name: name.trim(),
    Endpoint: endpoint.trim().replace(/\/$/, ''),
    IndexPrefix: prefix.trim(),
    APIKey: apiKey,
  };
  const validName = /^[\p{L}\p{N}][\p{L}\p{N} _.-]{0,47}$/u.test(target.Name);
  const validURL = validEndpoint(target.Endpoint);
  const validPrefix = /^[a-z0-9][a-z0-9_-]{0,62}$/.test(target.IndexPrefix);
  const keepKey = current.APIKey && current.Endpoint === target.Endpoint;
  const dirty =
    !current.Configured ||
    current.Name !== target.Name ||
    current.Endpoint !== target.Endpoint ||
    current.IndexPrefix !== target.IndexPrefix ||
    current.APIKey !== apiKey ||
    hasKey;
  const ready =
    dirty &&
    validName &&
    validURL &&
    validPrefix &&
    (!apiKey || keepKey || hasKey);
  const params = { environmentId };
  const version = { Version: current.Version };
  const update = useMutation({
    mutationFn: async (remove: boolean) => {
      const body = remove
        ? { ...version, Remove: true }
        : {
            ...version,
            ...target,
            Key: apiKey
              ? keyInput.current?.value.trim() || undefined
              : undefined,
          };
      try {
        return (await axios.put<Connection>(url, body, { params })).data;
      } catch (err) {
        throw parseAxiosError(
          err,
          'Unable to update the Elasticsearch connection'
        );
      }
    },
    onSuccess: (next) => {
      clearKey();
      saved(next);
    },
  });
  const test = useMutation({
    mutationFn: async () => {
      try {
        const { data } = await axios.post<{ OK: boolean }>(url, version, {
          params,
          timeout: 30000,
        });
        return data.OK;
      } catch (err) {
        throw parseAxiosError(
          err,
          'Unable to check the Elasticsearch connection'
        );
      }
    },
  });
  const busy = update.isLoading || test.isLoading;
  const error = update.error || test.error;
  function reset() {
    setRemoving(false);
    resetStatus();
    test.reset();
    update.reset();
  }
  function clearKey() {
    if (keyInput.current) keyInput.current.value = '';
    setHasKey(false);
  }
  return (
    <>
      <fieldset
        className="min-w-0 space-y-3"
        disabled={!editable || busy}
        onChange={reset}
      >
        <div className="flex flex-wrap items-start gap-3">
          <label>
            Connection name
            <input
              className="form-control"
              placeholder="Orders"
              maxLength={48}
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <label className="min-w-[220px] flex-1">
            Elasticsearch endpoint
            <input
              className="form-control"
              placeholder="https://logs.example.org:9200"
              value={endpoint}
              type="url"
              onChange={(e) => {
                setEndpoint(e.target.value);
                clearKey();
              }}
            />
          </label>
          <label>
            Index prefix
            <input
              className="form-control"
              placeholder="orders"
              value={prefix}
              maxLength={63}
              onChange={(e) => setPrefix(e.target.value)}
            />
          </label>
        </div>
        {name && !validName && (
          <p role="alert">
            Begin the connection name with a letter or digit. Use letters,
            digits, spaces, dots, hyphens and underscores.
          </p>
        )}
        {endpoint && !validURL && (
          <p role="alert">
            Enter an HTTPS address reachable from Vector. Omit credentials,
            query strings and fragments.
          </p>
        )}
        {prefix && !validPrefix && (
          <p role="alert">
            Start with a lowercase letter or digit. Use lowercase letters,
            digits, hyphens and underscores.
          </p>
        )}
        {validPrefix && (
          <p className="text-sm">
            Daily index (UTC) ·{' '}
            <code>
              {target.IndexPrefix}-env-{environmentId}-YYYY.MM.DD
            </code>
          </p>
        )}
        <div className="flex flex-wrap items-end gap-3">
          <label>
            Authentication
            <select
              className="form-control"
              value={apiKey ? 'key' : 'gateway'}
              onChange={(e) => {
                setApiKey(e.target.value === 'key');
                clearKey();
              }}
            >
              <option value="key">Elasticsearch API key</option>
              <option value="gateway">Managed by HTTPS gateway</option>
            </select>
          </label>
          {apiKey && editable && (
            <label className="min-w-[220px] flex-1">
              Encoded API key
              <input
                ref={keyInput}
                className="form-control"
                type="password"
                autoComplete="new-password"
                placeholder={
                  keepKey
                    ? 'Leave blank to keep the saved key'
                    : 'Paste the encoded value without the ApiKey prefix'
                }
                onChange={(e) => setHasKey(!!e.target.value.trim())}
              />
            </label>
          )}
        </div>
      </fieldset>
      <div className="flex flex-wrap items-center gap-3">
        {editable && !removing && (
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => update.mutate(false)}
            disabled={!ready || busy}
          >
            Save connection
          </button>
        )}
        {current.Configured && current.Managed && !removing && (
          <button
            type="button"
            className="btn btn-default"
            disabled={busy || dirty}
            onClick={() => {
              reset();
              test.mutate();
            }}
          >
            {test.isLoading ? 'Testing…' : 'Test connection'}
          </button>
        )}
        {current.Configured &&
          editable &&
          (removing ? (
            <>
              <span>Remove the saved connection for {current.Name}?</span>
              <button
                type="button"
                className="btn btn-danger"
                disabled={busy}
                onClick={() => update.mutate(true)}
              >
                Confirm removal
              </button>
              <button
                type="button"
                className="btn btn-default"
                disabled={busy}
                onClick={reset}
              >
                Cancel
              </button>
            </>
          ) : (
            <button
              type="button"
              className="btn btn-default"
              disabled={busy}
              onClick={() => {
                reset();
                setRemoving(true);
              }}
            >
              Remove connection
            </button>
          ))}
      </div>
      {current.Configured && current.Managed && (
        <small>
          {dirty && 'Save changes to test the new settings. '}
          Vector checks cluster health from the Docker host. This may require
          the monitor privilege. Verify indexing separately.
        </small>
      )}
      {test.isSuccess &&
        (test.data ? (
          <p role="status">
            Vector reached the Elasticsearch cluster health endpoint.
          </p>
        ) : (
          <p role="alert">
            Vector could not verify Elasticsearch cluster health.
          </p>
        ))}
      {!!error && (
        <p role="alert">
          {(error as Error).message}{' '}
          <button
            type="button"
            className="btn btn-default btn-xs"
            onClick={refresh}
          >
            Reload settings
          </button>
        </p>
      )}
    </>
  );
}
