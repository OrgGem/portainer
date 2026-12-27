import { useQuery } from '@tanstack/react-query';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';
import { withError } from '@/react-tools/react-query';
import { UserId } from '@/portainer/users/types';

import { EffectiveAccessViewerDatatable } from './EffectiveAccessViewerDatatable';
import { AccessViewerPolicyModel } from './model';

export function EffectiveAccessViewer({
  userId,
  environmentIds,
}: {
  userId: UserId | null;
  environmentIds?: number[];
}) {
  const query = useUserEffectiveAccess(userId);

  if (!userId) {
    return null;
  }

  if (query.isLoading) return <p>Loading effective access...</p>;
  if (query.isError)
    return <p role="alert">Unable to load effective access.</p>;
  const dataset = (query.data || []).filter(
    (r) => !environmentIds || environmentIds.includes(r.endpointId)
  );
  if (environmentIds && !dataset.length)
    return <p>No legacy access for this user on this host.</p>;
  return <EffectiveAccessViewerDatatable dataset={dataset} />;
}

function useUserEffectiveAccess(userId: UserId | null) {
  return useQuery({
    queryKey: ['users', userId, 'effective-access'],
    queryFn: () => getUserEffectiveAccess(userId as UserId),
    enabled: !!userId,
    ...withError('Unable to retrieve effective access'),
  });
}

async function getUserEffectiveAccess(userId: UserId) {
  try {
    const { data } = await axios.get<AccessViewerPolicyModel[]>(
      `/users/${userId}/effective-access`
    );
    return data;
  } catch (err) {
    throw parseAxiosError(err);
  }
}
