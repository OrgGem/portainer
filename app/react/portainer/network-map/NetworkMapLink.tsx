import { Waypoints } from 'lucide-react';

import { useIsStandalone } from '@/react/docker/proxy/queries/useInfo';
import { useEnvironmentId } from '@/react/hooks/useEnvironmentId';
import { useIsPureAdmin } from '@/react/hooks/useUser';
import { useEnvironment } from '@/react/portainer/environments/queries/useEnvironment';

import { Link } from '@@/Link';

import { supportsNetworkMap } from './supportsNetworkMap';

interface Props {
  kind: 'project' | 'network' | 'container';
  id?: string;
}

export function NetworkMapLink({ kind, id }: Props) {
  const environmentId = useEnvironmentId();
  const admin = useIsPureAdmin();
  const { data: supported } = useEnvironment(
    admin && id ? environmentId : undefined,
    supportsNetworkMap
  );
  const standalone = useIsStandalone(environmentId, {
    enabled: !!supported && admin,
  });

  if (!admin || !id || !supported || !standalone) return null;

  return (
    <Link
      to="portainer.networkMap"
      params={{ environmentId, focus: `${kind}/${id}` }}
      className="btn btn-default btn-sm"
      data-cy={`${kind}-view-on-map`}
    >
      <Waypoints className="icon mr-1" /> View on map
    </Link>
  );
}
