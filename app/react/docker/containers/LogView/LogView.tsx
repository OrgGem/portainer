import { useCurrentStateAndParams } from '@uirouter/react';
import { useQuery } from '@tanstack/react-query';

import { logMappings } from '@api/sdk.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';
import { isAxiosError } from '@/react/portainer/services/axios/utils/isAxiosError';
import { useContainers } from '@/react/docker/containers/queries/useContainers';
import { useContainer } from '@/react/docker/containers/queries/useContainer';
import { ContainerDetailsViewModel } from '@/docker/models/containerDetails';
import { trimContainerName } from '@/docker/filters/utils';
import { useEnvironmentId } from '@/react/hooks/useEnvironmentId';
import { useIsPureAdmin } from '@/react/hooks/useUser';

import { Alert } from '@@/Alert';
import { ViewLoading } from '@@/ViewLoading';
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
      handleErrorsLocally: true,
      select: (c) => new ContainerDetailsViewModel(c),
    }
  );
  const { error } = containerQuery;
  const forbidden = isAxiosError(error) && error.response?.status === 403;
  // Logs and inspect are separate permissions. The list only supplies optional
  // metadata, so never wait for it before requesting the logs.
  const { data: summary } = useContainers(environmentId, {
    enabled: forbidden,
    handleErrorsLocally: true,
    nodeName,
    filters: { id: [containerId] },
    select: (containers) =>
      containers.length === 1 && containers[0].Id.startsWith(containerId)
        ? containers[0]
        : containers.find((c) => c.Id === containerId),
  });

  if (containerQuery.isLoading) {
    return <ViewLoading message="Loading container..." />;
  }

  // A failed refresh must not remove the logs which are already shown.
  if (containerQuery.isError && !forbidden && !containerQuery.data) {
    return (
      <Alert color="error" className="mx-4">
        {parseAxiosError(error, 'Unable to retrieve container').message}
      </Alert>
    );
  }

  const container = forbidden ? undefined : containerQuery.data;
  const logDriver = container?.HostConfig?.LogConfig?.Type;
  const labels = container ? container.Config?.Labels : summary?.Labels;
  const rawName = container ? container.Name : summary?.Names[0];
  const name =
    rawName && rawName !== '<empty_name>'
      ? trimContainerName(rawName)
      : containerId.slice(0, 12);

  return (
    <>
      <PageHeader
        title="Container logs"
        breadcrumbs={[
          { label: 'Containers', link: 'docker.containers' },
          container
            ? {
                label: name,
                link: 'docker.containers.container',
                linkParams: { id: containerId },
              }
            : name,
          'Logs',
        ]}
      />
      <LogLinks
        environmentId={environmentId}
        containerId={container?.Id || summary?.Id || containerId}
        isStackContainer={!!labels?.['com.docker.compose.project']}
      />
      {logDriver !== 'none' ? (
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
