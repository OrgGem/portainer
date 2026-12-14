import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Layers, RefreshCw } from 'lucide-react';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';
import { queryKeys } from '@/react/common/stacks/queries/query-keys';
import { StackStatus } from '@/react/common/stacks/types';

import { Alert } from '@@/Alert';
import { Button } from '@@/buttons';
import { confirm } from '@@/modals/confirm';
import { ModalType } from '@@/modals/Modal/types';
import { buildConfirmButton } from '@@/modals/utils';

import { DeploymentHistory, HistoryPage } from './Deployments';

interface Page extends HistoryPage {
  Status: StackStatus;
  Version: string;
  CanRedeploy: boolean;
}

export function FileDeployments({
  stackId,
  stackName,
  canDeploy,
}: {
  stackId: number;
  stackName: string;
  canDeploy: boolean;
}) {
  const [offset, setOffset] = useState(0);
  const client = useQueryClient();
  const base = '/stacks/' + stackId;
  const page = useQuery({
    queryKey: [...queryKeys.stack(stackId), 'file-deployments', offset],
    queryFn: async () =>
      (await axios.get<Page>(base + '/deployments', { params: { offset } }))
        .data,
    refetchInterval: 30000,
    refetchOnWindowFocus: false,
  });
  const action = useMutation({
    mutationFn: async (version: string) => {
      try {
        await axios.post(base + '/redeploy', { Version: version });
      } catch (error) {
        throw parseAxiosError(error, 'Could not start deployment');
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
        Unable to read Compose deployment history. Check stack and environment
        access.
      </Alert>
    );
  if (!data) return <p>Loading deployment history…</p>;

  const busy = action.isLoading || data.Status === StackStatus.Deploying;
  return (
    <section className="space-y-5" aria-label="Compose deployments">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h3 className="m-0 flex items-center gap-2 text-base font-semibold">
          <Layers size={18} /> Compose deployments
        </h3>
        <div className="flex items-center gap-3 text-sm">
          {data.Agent && <span>Docker Agent</span>}
          <span role="status">
            Last recorded stack state · {StackStatus[data.Status]}
          </span>
          <Button
            data-cy="deployment-refresh"
            color="light"
            icon={RefreshCw}
            disabled={page.isFetching}
            onClick={() => page.refetch()}
          >
            Refresh
          </Button>
        </div>
      </div>
      {data.CanRedeploy && canDeploy && (
        <div className="flex flex-wrap items-center gap-3">
          <Button
            data-cy="stack-redeploy"
            disabled={busy}
            onClick={() => redeploy(data.Version)}
          >
            Redeploy stack
          </Button>
          <span className="text-sm">
            Recreate containers using the saved Compose file and environment
            variables.
          </span>
        </div>
      )}
      {action.error instanceof Error && (
        <Alert color="error">{action.error.message}</Alert>
      )}
      <DeploymentHistory data={data} offset={offset} setOffset={setOffset} />
    </section>
  );

  async function redeploy(version: string) {
    const accepted = await confirm({
      title: 'Redeploy ' + stackName + '?',
      modalType: ModalType.Warn,
      message:
        'This recreates the stack containers on the current Docker host. Services may be briefly unavailable. Data outside mounted volumes may be lost.',
      confirmButton: buildConfirmButton('Redeploy', 'danger'),
    });
    if (accepted) action.mutate(version);
  }
}
