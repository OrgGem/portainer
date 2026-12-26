import { ShieldCheck } from 'lucide-react';

import { useIsStandalone } from '@/react/docker/proxy/queries/useInfo';
import { useEnvironmentId } from '@/react/hooks/useEnvironmentId';
import { useIsPureAdmin } from '@/react/hooks/useUser';
import { useEnvironment } from '@/react/portainer/environments/queries/useEnvironment';
import { supportsNetworkMap } from '@/react/portainer/network-map/supportsNetworkMap';

import { Link } from '@@/Link';

export function ResourcePolicyLink({
  scope,
  target,
}: {
  scope: 'stack' | 'container';
  target?: string;
}) {
  const endpointId = useEnvironmentId();
  const admin = useIsPureAdmin();
  const { data: supported } = useEnvironment(
    admin && target ? endpointId : undefined,
    supportsNetworkMap
  );
  const standalone = useIsStandalone(endpointId, {
    enabled: !!supported && admin,
  });
  if (!admin || !target || !supported || !standalone) return null;

  return (
    <Link
      to="docker.monitoring"
      params={{ endpointId, resource: `${scope}/${target}` }}
      className="btn btn-default btn-sm"
      data-cy={`${scope}-resource-policy`}
    >
      <ShieldCheck className="icon mr-1" /> Resource management
    </Link>
  );
}
