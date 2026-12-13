import { useState } from 'react';

import { useIdParam } from '@/react/hooks/useIdParam';

import { PageHeader } from '@@/PageHeader';
import { ResourceDetailHeaderSkeleton } from '@@/ResourceDetailHeader/ResourceDetailHeaderSkeleton';
import { Alert } from '@@/Alert';

import { Deployments } from '../../deployments/Deployments';
import { useWorkflow } from '../queries/useWorkflow';
import { Workflow } from '../types';

import { WorkflowResourceHeader } from './WorkflowResourceHeader';
import { OverviewTab } from './OverviewTab';

const breadcrumbs = [
  { label: 'GitOps Workflows', link: 'portainer.gitops.workflows' },
  'Workflow',
];

export function ItemView() {
  const workflowId = useIdParam('workflowId');

  const workflowQuery = useWorkflow(workflowId);
  const workflow = workflowQuery.data;

  if (workflowQuery.isLoading) {
    return (
      <>
        <PageHeader breadcrumbs={breadcrumbs} />
        <div className="mx-4 mb-4 space-y-4">
          <ResourceDetailHeaderSkeleton statBlockCount={1} />
        </div>
      </>
    );
  }

  if (!workflow || workflowQuery.isError) {
    const error = workflowQuery.error;

    return (
      <>
        <PageHeader breadcrumbs={breadcrumbs} />
        <div className="mx-4 mb-4 space-y-4">
          <Alert color="error">
            Failed loading workflow:{' '}
            {error instanceof Error ? error.message : 'Unknown error'}
          </Alert>
        </div>
      </>
    );
  }

  return <PageContent workflow={workflow} />;
}

function PageContent({ workflow }: { workflow: Workflow }) {
  const [history, setHistory] = useState(false);
  const stacks = workflow.artifacts.filter(
    (a) => a.type === 'stack' && a.platform === 'dockerStandalone'
  );
  return (
    <>
      <PageHeader
        breadcrumbs={[
          { label: 'GitOps Workflows', link: 'portainer.gitops.workflows' },
          workflow.name,
        ]}
        reload
      />
      <div className="mx-4 space-y-4 pb-4">
        <WorkflowResourceHeader workflow={workflow} />
        {stacks.length > 0 && (
          <div className="flex gap-3" role="group" aria-label="Workflow view">
            <button
              className={history ? 'btn btn-default' : 'btn btn-primary'}
              type="button"
              aria-pressed={!history}
              onClick={() => setHistory(false)}
            >
              Overview
            </button>
            <button
              className={history ? 'btn btn-primary' : 'btn btn-default'}
              type="button"
              aria-pressed={history}
              onClick={() => setHistory(true)}
            >
              Deployments
            </button>
          </div>
        )}
        {history && stacks.length > 0 ? (
          stacks.map((stack) => (
            <div
              key={stack.id}
              className="rounded-lg bg-white p-4 th-dark:bg-gray-9"
            >
              {stacks.length > 1 && <h3>{stack.name}</h3>}
              <Deployments stackId={stack.id} />
            </div>
          ))
        ) : (
          <OverviewTab workflow={workflow} />
        )}
      </div>
    </>
  );
}
