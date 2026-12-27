import { useCurrentUser } from '@/react/hooks/useUser';

import { Link } from '@@/Link';
import { Widget, WidgetBody } from '@@/Widget';

import { ResourceControlType, ResourceId } from './types';

export function AccessSummary({
  environmentId,
  resourceType,
  resourceId,
}: {
  environmentId: number;
  resourceType?: ResourceControlType;
  resourceId?: ResourceId;
}) {
  const { user, isPureAdmin } = useCurrentUser();
  const resourceKind =
    resourceType && ResourceControlType[resourceType].toLowerCase();
  const actions = user.StandaloneAccessActions?.[environmentId] || [];
  const params = { environmentId, resourceKind, resourceId };
  return (
    <Widget>
      <WidgetBody>
        <h4>Group access · Enforced</h4>
        <p>
          Group assignments and role scopes control access on this Docker host.
          Legacy ownership and stack grants are inactive.
        </p>
        {isPureAdmin ? (
          <div className="flex flex-wrap gap-4">
            <Link
              to="portainer.roles"
              params={{ ...params, tab: resourceKind ? 'roles' : 'groups' }}
              data-cy="access-manage"
            >
              Manage access
            </Link>
            <Link
              to="portainer.roles"
              params={{ ...params, tab: 'effective' }}
              data-cy="access-explain"
            >
              Check effective access
            </Link>
          </div>
        ) : (
          <details>
            <summary>My environment permissions</summary>
            <p>Resource limits may further restrict these permissions.</p>
            {actions.join(', ') || 'No permissions'}
          </details>
        )}
      </WidgetBody>
    </Widget>
  );
}
