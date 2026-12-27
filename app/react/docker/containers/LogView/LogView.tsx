import { useCurrentStateAndParams } from '@uirouter/react';
import { useQuery } from '@tanstack/react-query';

import { logMappings } from '@api/sdk.gen';

import { useContainer } from '@/react/docker/containers/queries/useContainer';
import { ContainerDetailsViewModel } from '@/docker/models/containerDetails';
import { trimContainerName } from '@/docker/filters/utils';
import { useEnvironmentId } from '@/react/hooks/useEnvironmentId';
import { useIsPureAdmin } from '@/react/hooks/useUser';

import { InformationPanel } from '@@/InformationPanel';
import { TextTip } from '@@/Tip/TextTip';
import { Link } from '@@/Link';
import { PageHeader } from '@@/PageHeader';

import { ContainerLogs } from './ContainerLogs';

export function LogView() {
  const {
    params: { id: containerId, nodeName },
  } = useCurrentStateAndParams();
  const environmentId = useEnvironmentId();

  const containerQuery = useContainer(
    { environmentId, containerId, nodeName },
    {
      select: (c) => new ContainerDetailsViewModel(c),
    }
  );
  const container = containerQuery.data;
  if (!container) {
    return null;
  }

  const logDriver = container.HostConfig?.LogConfig?.Type;
  const logsEnabled = !!logDriver && logDriver !== 'none';
  const name = trimContainerName(container.Name);

  return (
    <>
      <PageHeader
        title="Container logs"
        breadcrumbs={[
          { label: 'Containers', link: 'docker.containers' },
          {
            label: name,
            link: 'docker.containers.container',
            linkParams: { id: containerId },
          },
          'Logs',
        ]}
      />
      <LogLinks
        environmentId={environmentId}
        containerId={container.Id || containerId}
        isStackContainer={
          !!container.Config?.Labels?.['com.docker.compose.project']
        }
      />
      {logsEnabled ? (
        <ContainerLogs
          key={`${environmentId}/${containerId}`}
          environmentId={environmentId}
          containerId={containerId}
          containerName={name}
          nodeName={nodeName}
        />
      ) : (
        <LogsDisabledInfoPanel />
      )}
    </>
  );
}

function LogLinks({
  environmentId,
  containerId,
  isStackContainer,
}: {
  environmentId: number;
  containerId: string;
  isStackContainer: boolean;
}) {
  const isAdmin = useIsPureAdmin();
  // External search is optional, so a failure only hides its link.
  const grafana = useQuery(
    ['log-mappings', 'grafana', environmentId, containerId],
    async () => {
      const { data } = await logMappings({
        query: { environmentId, grafanaContainer: containerId },
      });
      return data.URL || '';
    },
    { retry: false }
  );

  return (
    <div className="mx-4 mb-3 flex flex-wrap gap-3">
      <Link
        to="portainer.logMappings"
        params={{
          environmentId,
          search: containerId,
          containerId: isStackContainer ? null : containerId,
        }}
        data-cy="log-export-mappings-link"
      >
        Log export mappings
      </Link>
      {isAdmin && (
        <Link
          to="portainer.logMappings"
          params={{ environmentId, search: containerId, archive: '1' }}
          data-cy="log-archive-link"
        >
          Search archived logs
        </Link>
      )}
      {grafana.data && (
        <a href={grafana.data} target="_blank" rel="noopener noreferrer">
          Open in Grafana
        </a>
      )}
    </div>
  );
}

function LogsDisabledInfoPanel() {
  const {
    params: { id: containerId, nodeName },
  } = useCurrentStateAndParams();

  return (
    <div className="row">
      <div className="col-sm-12">
        <InformationPanel>
          <TextTip color="blue">
            Logging is disabled for this container. If you want to re-enable
            logging, please{' '}
            <Link
              to="docker.containers.new"
              params={{ from: containerId, nodeName }}
              data-cy="redeploy-container-link"
            >
              redeploy your container
            </Link>{' '}
            and select a logging driver in the &quot;Command & logging&quot;
            panel.
          </TextTip>
        </InformationPanel>
      </div>
    </div>
  );
}
