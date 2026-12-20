import { Search } from 'lucide-react';

import { truncate } from '@/portainer/filters/filters';
import { Authorized } from '@/react/hooks/useUser';
import { EnvironmentId } from '@/react/portainer/environments/types';

import { Button } from '@@/buttons';
import { Link } from '@@/Link';

interface Props {
  name: string;
  environmentId?: EnvironmentId;
  nodeName?: string;
  isBrowseVisible: boolean;
}

export function VolumeLink({
  name,
  nodeName,
  isBrowseVisible,
  environmentId,
}: Props) {
  const params = {
    id: name,
    nodeName,
    ...(environmentId && { endpointId: environmentId }),
  };
  return (
    <>
      <Link
        to="docker.volumes.volume"
        params={params}
        data-cy={`volume-link-${name}`}
        title={name}
      >
        {truncate(name, 40)}
      </Link>
      {isBrowseVisible && (
        <Authorized
          authorizations="DockerAgentBrowseList"
          environmentId={environmentId}
        >
          <Button
            className="ml-2"
            icon={Search}
            color="primary"
            size="xsmall"
            as={Link}
            props={{
              to: 'docker.volumes.volume.browse',
              params,
            }}
            data-cy={`volume-browse-button-${name}`}
          >
            Browse
          </Button>
        </Authorized>
      )}
    </>
  );
}
