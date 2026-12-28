import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { GitCommit, History, ShieldCheck } from 'lucide-react';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';
import { notifySuccess } from '@/portainer/services/notifications';
import { queryKeys } from '@/react/common/stacks/queries/query-keys';

import { Alert } from '@@/Alert';
import { Button } from '@@/buttons';

import {
  DeploymentSettings,
  DeploymentSettingsData,
  DeploymentSettingsRequest,
  modeLabels,
} from './DeploymentSettings';

interface Promotion {
  StackID: number;
  RunID: string;
  Commit: string;
}

interface BuildInfo {
  Verified?: boolean;
  Workflow?: string;
  Release?: string;
  Repository: string;
  Commit: string;
  Run: string;
}
interface Run {
  EndorsedBy?: string;
  Promotion?: Promotion;
  CI?: BuildInfo;
  ID: string;
  Status: string;
  Reason: string;
  Commit: string;
  Ref: string;
  Started: number;
  Finished: number;
  Actor: string;
  Trigger: string;
}
export interface HistoryPage {
  Agent?: boolean;
  LastSuccess?: Run;
  LastAttempt?: Run;
  Events: Run[] | null;
  Total: number;
  GrafanaLinks?: Record<string, string>;
}
interface Page extends HistoryPage, DeploymentSettingsData {
  AwaitingReview?: string;
  Deployed: string;
  CanReview: boolean;
  LastDetected?: Run;
}
interface Preview {
  EndorsedBy?: string;
  CanFinalize?: boolean;
  Promotion?: Promotion;
  CI?: BuildInfo;
  ID: string;
  Commit: string;
  Total: number;
  Expires: number;
  Blocked: string;
  Files: { Path: string; Action: string }[] | null;
  Services:
    | {
        Name: string;
        Action: string;
        Before: string;
        After: string;
        Build?: { Context: string; Dockerfile: string };
      }[]
    | null;
  Warnings: string[] | null;
}
type Request =
  | DeploymentSettingsRequest
  | { Action: 'preview' }
  | { Action: 'approve' | 'retry' | 'reject' | 'endorse'; ID: string };

export function Deployments({ stackId }: { stackId: number }) {
  const [offset, setOffset] = useState(0);
  const [preview, setPreview] = useState<Preview>();
  const client = useQueryClient();
  const base = `/stacks/${stackId}/git`;
  const page = useQuery({
    queryKey: [...queryKeys.stack(stackId), 'deployments', offset],
    queryFn: async () =>
      (await axios.get<Page>(`${base}/deployments`, { params: { offset } }))
        .data,
    refetchInterval: 30000,
    refetchOnWindowFocus: false,
  });
  const action = useMutation({
    mutationFn: async (input: Request) => {
      try {
        const { data } = await axios.post<Preview>(`${base}/review`, input, {
          timeout: 1100000,
        });
        return input.Action === 'preview' ? data : undefined;
      } catch (error) {
        throw parseAxiosError(error, 'Git operation failed');
      }
    },
    onMutate: () => setPreview(undefined),
    onSuccess: (data, input) => {
      setPreview(data);
      if (input.Action === 'settings') {
        notifySuccess('Deployment settings saved', modeLabels[input.Mode]);
      }
    },
    onSettled: () => {
      setOffset(0);
      return client.invalidateQueries(queryKeys.stack(stackId));
    },
  });
  const data = page.data;
  if (page.isError)
    return (
      <Alert color="error">
        Unable to read deployment history. Check stack and source access.
      </Alert>
    );
  if (!data) return <p>Loading deployment history…</p>;
  const retry =
    !!preview &&
    data.LastAttempt?.Status === 'failed' &&
    data.LastAttempt.Commit === preview.Commit;
  return (
    <section className="space-y-5" aria-label="Git deployments">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h3 className="m-0 flex items-center gap-2 text-base font-semibold">
          <GitCommit size={18} /> Git deployments
        </h3>
        <span className="flex flex-wrap items-center gap-2 break-all text-sm">
          {data.Agent && <span>Docker Agent</span>}
          <ShieldCheck size={16} />
          <span>
            Deployment mode · {modeLabels[data.Mode]}
            {data.LegacyMode && ' (legacy)'}
          </span>
          {data.CanReview && data.Mode === 'automatic' && data.IdentityName && (
            <span>· {data.IdentityName}</span>
          )}
        </span>
      </div>
      <div className="grid gap-3 sm:grid-cols-3">
        <Revision title="Last detected" run={data.LastDetected} />
        <Revision title="Last deployment attempt" run={data.LastAttempt} />
        <Revision
          title="Last successful deployment"
          run={data.LastSuccess}
          fallback={data.Deployed}
        />
      </div>
      {data.CanReview && (
        <div className="space-y-3">
          {data.Policy && (
            <div className="flex flex-wrap gap-3 text-sm font-medium">
              {data.Policy.PublicKey && (
                <span>Signed CI required · {data.Policy.Repository}</span>
              )}
              {data.Policy.DualApproval && (
                <span>Two administrators required</span>
              )}
              {!!data.Policy.PromoteFrom && (
                <span>Promotion from stack #{data.Policy.PromoteFrom}</span>
              )}
            </div>
          )}
          {data.AwaitingReview && (
            <div role="status" className="rounded-lg bg-blue-2 p-3 text-blue-9">
              {data.AwaitingReview} approved this release. A different
              administrator must check changes and approve the deployment.
            </div>
          )}
          <DeploymentSettings
            key={JSON.stringify([
              stackId,
              data.Revision,
              data.Mode,
              data.IdentityID,
            ])}
            data={data}
            busy={action.isLoading}
            save={action.mutate}
          />
          <Button
            data-cy="git-preview"
            onClick={() => action.mutate({ Action: 'preview' })}
            disabled={action.isLoading}
          >
            Check changes
          </Button>
          {!data.ApprovalRequired && (
            <span className="ml-3 text-sm">
              Choose Require approval to deploy from a preview.
            </span>
          )}
          {action.isLoading && <p role="status">Git operation in progress…</p>}
          {action.error instanceof Error && (
            <Alert color="error">{action.error.message}</Alert>
          )}
          {preview && (
            <Changes
              key={preview.ID || preview.Commit}
              preview={preview}
              retry={retry}
              dual={!!data.Policy?.DualApproval}
              endorse={() =>
                action.mutate({ Action: 'endorse', ID: preview.ID })
              }
              reject={() => action.mutate({ Action: 'reject', ID: preview.ID })}
              approve={() =>
                action.mutate({
                  Action: retry ? 'retry' : 'approve',
                  ID: preview.ID,
                })
              }
            />
          )}
        </div>
      )}
      <DeploymentHistory
        data={data}
        offset={offset}
        setOffset={setOffset}
        git
      />
    </section>
  );
}

export function DeploymentHistory({
  data,
  offset,
  setOffset,
  git = false,
}: {
  data: HistoryPage;
  offset: number;
  setOffset: (value: number) => void;
  git?: boolean;
}) {
  return (
    <>
      <div className="flex items-center justify-between">
        <h4 className="m-0 flex items-center gap-2 text-sm font-semibold">
          <History size={16} /> Deployment history
        </h4>
        <span className="text-xs">Latest {data.Total} of up to 100 runs</span>
      </div>
      {!data.Events?.length ? (
        <p>
          {git
            ? 'No Git operations recorded yet.'
            : 'No Compose deployments recorded yet. New deployments will appear here.'}
        </p>
      ) : (
        <div className="overflow-x-auto">
          <table className="table-hover table text-sm">
            <thead>
              <tr>
                <th>Started</th>
                <th>Trigger / actor</th>
                {git && <th>Revision</th>}
                <th>Result</th>
                <th>Activity</th>
              </tr>
            </thead>
            <tbody>
              {data.Events.map((event) => (
                <tr key={event.ID}>
                  <td>{new Date(event.Started * 1000).toLocaleString()}</td>
                  <td>
                    {event.Trigger} · {event.Actor}
                    {event.EndorsedBy && (
                      <div>First approval · {event.EndorsedBy}</div>
                    )}
                    {event.Promotion && (
                      <div title={event.Promotion.RunID}>
                        Staging #{event.Promotion.StackID} ·{' '}
                        {event.Promotion.Commit.slice(0, 12)}
                      </div>
                    )}
                  </td>
                  {git && (
                    <td>
                      <code title={event.Commit}>
                        {event.Commit?.slice(0, 12) || '—'}
                      </code>{' '}
                      {event.Ref}
                      {event.CI && <BuildLink ci={event.CI} />}
                    </td>
                  )}
                  <td>
                    <Result status={event.Status} />
                  </td>
                  <td>
                    {data.GrafanaLinks?.[event.ID] && (
                      <div>
                        <a
                          target="_blank"
                          rel="noopener noreferrer"
                          href={data.GrafanaLinks[event.ID]}
                        >
                          View deployment logs
                        </a>
                        <small className="text-muted block">
                          Time window · 5 min before to 15 min after
                        </small>
                      </div>
                    )}
                    {event.Reason}{' '}
                    {event.Finished > 0 && (
                      <small>({event.Finished - event.Started}s)</small>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {data.Total > 10 && (
        <div className="flex gap-2">
          <Button
            data-cy="git-prev"
            color="light"
            disabled={!offset}
            onClick={() => setOffset(offset - 10)}
          >
            Newer
          </Button>
          <Button
            data-cy="git-next"
            color="light"
            disabled={offset + 10 >= data.Total}
            onClick={() => setOffset(offset + 10)}
          >
            Older
          </Button>
        </div>
      )}
    </>
  );
}

function BuildLink({ ci }: { ci: BuildInfo }) {
  return (
    <div>
      {ci.Verified && (
        <strong className="text-green-9" title={ci.Workflow}>
          Signature verified ·{' '}
        </strong>
      )}
      Application <code title={ci.Commit}>{ci.Commit.slice(0, 12)}</code>
      {' · '}
      <a
        href={`https://github.com/${ci.Repository}/actions/runs/${ci.Run}`}
        target="_blank"
        rel="noopener noreferrer"
      >
        {ci.Repository} · Run #{ci.Run}
      </a>
    </div>
  );
}

function Result({ status }: { status: string }) {
  const styles: Record<string, string> = {
    endorsed: 'bg-blue-2 text-blue-9',
    rejected: 'bg-orange-2 text-orange-9',
    success: 'bg-green-2 text-green-9',
    failed: 'bg-red-2 text-red-9',
    'fetch failed': 'bg-red-2 text-red-9',
    blocked: 'bg-orange-2 text-orange-9',
    detected: 'bg-blue-2 text-blue-9',
    running: 'bg-blue-2 text-blue-9',
  };
  return (
    <strong
      className={`inline-block whitespace-nowrap rounded-full px-2 py-1 text-xs ${styles[status] || 'bg-gray-2 text-gray-9'}`}
    >
      {status}
    </strong>
  );
}

function Revision({
  title,
  run,
  fallback,
}: {
  title: string;
  run?: Run;
  fallback?: string;
}) {
  const hash = run?.Commit || fallback;
  return (
    <div className="rounded-lg border border-solid border-gray-3 p-3 th-dark:border-gray-8">
      <div className="mb-2 text-xs font-medium">{title}</div>
      <strong className="font-mono" title={hash}>
        {hash?.slice(0, 12) || '—'}
      </strong>
      {run && (
        <div className="mt-1 text-xs">
          {run.Status} · {new Date(run.Started * 1000).toLocaleString()}
        </div>
      )}
    </div>
  );
}

function Changes({
  preview,
  retry,
  dual,
  endorse,
  reject,
  approve,
}: {
  preview: Preview;
  retry: boolean;
  dual: boolean;
  endorse: () => void;
  reject: () => void;
  approve: () => void;
}) {
  const [expired, setExpired] = useState(
    () => preview.Expires * 1000 <= Date.now()
  );
  useEffect(() => {
    const timer = window.setTimeout(
      () => setExpired(true),
      Math.min(2147483647, preview.Expires * 1000 - Date.now())
    );
    return () => window.clearTimeout(timer);
  }, [preview.Expires]);
  return (
    <div className="space-y-3 rounded-lg border border-solid border-gray-3 p-4 th-dark:border-gray-8">
      <h4 className="text-sm font-semibold">
        Review commit <code className="break-all">{preview.Commit}</code>
      </h4>
      {preview.CI && (
        <div>
          <BuildLink ci={preview.CI} />
          <small>
            {preview.CI.Verified ? (
              <>
                Signed build · <code>{preview.CI.Workflow}</code>
              </>
            ) : (
              'Reported by the configuration repository. CI status has not been verified.'
            )}
          </small>
        </div>
      )}
      {preview.Promotion && (
        <div
          className="rounded-lg bg-green-2 p-3 text-green-9"
          title={preview.Promotion.RunID}
        >
          Staging #{preview.Promotion.StackID} matches this build ·{' '}
          <code>{preview.Promotion.Commit.slice(0, 12)}</code>
        </div>
      )}
      {preview.Blocked && <Alert color="error">{preview.Blocked}</Alert>}
      {preview.Warnings?.map((message) => (
        <p key={message}>{message}</p>
      ))}
      {preview.Total > 0 ? (
        <details open>
          <summary>
            {preview.Total} changed {preview.Total === 1 ? 'file' : 'files'}
            {preview.Total > 100 ? ' (first 100 shown)' : ''}
          </summary>
          <ul>
            {preview.Files?.map((file) => (
              <li key={file.Path}>
                {file.Action} · <code>{file.Path}</code>
              </li>
            ))}
          </ul>
        </details>
      ) : (
        <p>No changes in watched paths.</p>
      )}
      {preview.Services?.map((svc) => (
        <div key={svc.Name} className="break-all text-sm">
          <strong>{svc.Name}</strong> ·{' '}
          {svc.Build && svc.Action === 'unchanged'
            ? 'Rebuild on deployment'
            : svc.Action}
          {svc.Before && svc.Before !== svc.After && (
            <div>
              Previous image <code>{svc.Before}</code>
            </div>
          )}
          {svc.Build && (
            <div>
              Build from <code>{svc.Build.Dockerfile}</code> · Context{' '}
              <code>{svc.Build.Context}</code>
            </div>
          )}
          {svc.After && (
            <div>
              {svc.Build ? 'Output image' : 'Candidate image'}{' '}
              <code>{svc.After}</code>
            </div>
          )}
        </div>
      ))}
      {preview.ID && expired && (
        <p role="status">Review expired. Check changes again.</p>
      )}
      {preview.ID && !expired && (
        <div className="flex flex-wrap items-center gap-3">
          {dual && !preview.EndorsedBy && (
            <Button data-cy="git-endorse" onClick={endorse}>
              Give first approval
            </Button>
          )}
          {dual && preview.EndorsedBy && !preview.CanFinalize && (
            <span>Waiting for another administrator</span>
          )}
          {(!dual || preview.CanFinalize) && (
            <Button data-cy="git-approve" onClick={approve}>
              {retry ? 'Retry' : 'Approve and deploy'}{' '}
              {preview.Commit.slice(0, 12)}
            </Button>
          )}
          <Button data-cy="git-reject" color="light" onClick={reject}>
            Reject
          </Button>
          <span>
            Review expires at{' '}
            {new Date(preview.Expires * 1000).toLocaleTimeString()}
          </span>
        </div>
      )}
    </div>
  );
}
