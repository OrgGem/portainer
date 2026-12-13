import { useState } from 'react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';

import { Environment } from './format';
import styles from './Logs.module.css';

interface Target {
  Name: string;
  Bucket: string;
  Region: string;
  Prefix: string;
  Binding: string;
}
interface Catalog {
  Agent?: boolean;
  Managed?: boolean;
  Version: number;
  Destinations: { ID: string; Name: string }[];
  Targets: Target[];
  Bindings: Record<string, string> | null;
  Active: Record<string, boolean>;
}
interface Report {
  Versioning: string;
  ObjectLock: string;
  Lifecycle: string;
  Rules: { Prefix: string; Days: number; NoncurrentDays: number }[];
}
const url = '/stacks/log-mappings';

export function S3Panel({
  environments,
  initial,
}: {
  environments: Environment[];
  initial: string;
}) {
  const [env, setEnv] = useState(initial || String(environments[0]?.ID || ''));
  if (!environments.length) return <p>No accessible Docker environments.</p>;
  return (
    <section aria-label="S3 destinations" className={styles.retention}>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <strong>S3 destinations</strong>
          <p className="text-muted text-sm">
            Link a destination to an approved bucket. Exports use the server IAM
            role and gzip compression.
          </p>
        </div>
        <label>
          Environment for S3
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
      <DestinationList key={env} environmentId={Number(env)} />
    </section>
  );
}

function DestinationList({ environmentId }: { environmentId: number }) {
  const [selected, select] = useState('');
  const query = useQuery({
    queryKey: ['log-s3', environmentId],
    queryFn: async () =>
      (await axios.get<Catalog>(url + '/s3', { params: { environmentId } }))
        .data,
    retry: false,
    cacheTime: 0,
    refetchOnWindowFocus: false,
  });
  const data = query.data;
  if (!data)
    return (
      <p role="status">
        {query.isLoading
          ? 'Loading S3 destinations…'
          : 'Unable to load S3 destinations.'}
      </p>
    );
  const dest =
    data.Destinations.find((d) => d.ID === selected) || data.Destinations[0];
  return (
    <>
      {!dest && (
        <p>
          Create an S3 destination in Stack or Container → Log export first.
        </p>
      )}
      {dest && (
        <label className="max-w-sm">
          S3 destination
          <select
            className="form-control"
            value={dest.ID}
            onChange={(e) => select(e.target.value)}
          >
            {data.Destinations.map((d) => (
              <option key={d.ID} value={d.ID}>
                {d.Name}
              </option>
            ))}
          </select>
        </label>
      )}
      {!data.Targets.length && (
        <p role="status">
          No approved buckets for this environment. Configure{' '}
          <code>PORTAINER_LOG_EXPORT_S3_TARGETS</code> on the Portainer server.
        </p>
      )}
      {dest && (
        <BindingEditor
          key={dest.ID + '-' + data.Version}
          environmentId={environmentId}
          data={data}
          id={dest.ID}
        />
      )}
    </>
  );
}

function BindingEditor({
  environmentId,
  data,
  id,
}: {
  environmentId: number;
  data: Catalog;
  id: string;
}) {
  const client = useQueryClient();
  const previous = data.Bindings?.[id];
  const current = data.Targets.find((t) => t.Binding === previous);
  const [binding, setBinding] = useState(current?.Binding || '');
  const target = data.Targets.find((t) => t.Binding === binding);
  const save = useMutation({
    mutationFn: async () => {
      try {
        await axios.put(
          url,
          {
            Action: 'bind-s3',
            ID: id,
            Version: data.Version,
            Binding: binding,
          },
          { params: { environmentId } }
        );
      } catch (e) {
        throw parseAxiosError(e, 'Could not link S3 destination');
      }
    },
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries(['log-s3', environmentId]),
        client.invalidateQueries(['log-mappings']),
      ]);
    },
  });
  return (
    <>
      <div className="flex flex-wrap items-end gap-3">
        <label>
          Approved bucket
          <select
            className="form-control"
            disabled={data.Active[id] || save.isLoading}
            value={binding}
            onChange={(e) => setBinding(e.target.value)}
          >
            <option value="">Select a target</option>
            {data.Targets.map((t) => (
              <option key={t.Binding} value={t.Binding}>
                {t.Name} · {t.Bucket} · {t.Region}
              </option>
            ))}
          </select>
        </label>
        <button
          className="btn btn-primary"
          type="button"
          onClick={() => save.mutate()}
          disabled={
            !target || target === current || data.Active[id] || save.isLoading
          }
        >
          Link destination
        </button>
        <span className={styles.badge}>
          {current ? 'Linked to ' + current.Name : 'Unlinked'}
        </span>
      </div>
      {previous && !current && (
        <p role="alert">
          The approved target has changed or is unavailable. Export is
          suspended.
        </p>
      )}
      {data.Active[id] && (
        <p>
          Stop all active rules for this destination before changing the bucket.
        </p>
      )}
      {save.isError && <p role="alert">{(save.error as Error).message}</p>}
      {target && (
        <div className="space-y-2">
          <code className="break-all">
            s3://{target.Bucket}/{target.Prefix}/env-{environmentId}/s3-{id}/
          </code>
          {target === current ? (
            data.Agent || data.Managed ? (
              <p>
                Vector uses the Docker host IAM role. Check access and Lifecycle
                in Amazon S3.
              </p>
            ) : (
              <Lifecycle environmentId={environmentId} id={id} />
            )
          ) : (
            <p>
              Linking changes the destination for future exports from every rule
              using this alias. Existing objects stay in their original bucket.
            </p>
          )}
        </div>
      )}
    </>
  );
}

function Lifecycle({
  environmentId,
  id,
}: {
  environmentId: number;
  id: string;
}) {
  const inspect = useMutation({
    mutationFn: async () => {
      try {
        return (
          await axios.post<Report>(url + '/s3', null, {
            params: { environmentId, destinationId: id },
          })
        ).data;
      } catch (e) {
        throw parseAxiosError(e, 'Unable to inspect S3 Lifecycle');
      }
    },
  });
  const report = inspect.data;
  return (
    <div className="space-y-2">
      <strong>S3 Lifecycle</strong>
      <p>
        Configure expiration in AWS for the <code>continuous/</code> and{' '}
        <code>manual/</code> prefixes under this path. Portainer only reads
        bucket policies.
      </p>
      <button
        type="button"
        className="btn btn-default"
        onClick={() => inspect.mutate()}
        disabled={inspect.isLoading}
      >
        {inspect.isLoading ? 'Checking…' : 'Check Lifecycle'}
      </button>
      {inspect.isError && (
        <div role="alert">{(inspect.error as Error).message}</div>
      )}
      {report && (
        <div role="status" className={styles.estimate}>
          <p>
            Lifecycle · {report.Lifecycle} | Versioning · {report.Versioning} |
            Object Lock · {report.ObjectLock}
          </p>
          {report.Rules.map((r, i) => (
            <p key={`${r.Prefix}-${i}`}>
              {r.Prefix} · Current {r.Days ? r.Days + ' days' : 'unspecified'} ·
              Noncurrent{' '}
              {r.NoncurrentDays ? r.NoncurrentDays + ' days' : 'unspecified'}
            </p>
          ))}
          {!report.Rules.length && (
            <p>No matching day-based expiration confirmed.</p>
          )}
          <div>
            Review unknown settings, conditional rules, version history and
            retention locks in AWS. This check does not verify upload
            permissions.
          </div>
        </div>
      )}
    </div>
  );
}
