import { useQuery } from '@tanstack/react-query';

import { logCollector, logMappingUpdate } from '@api/sdk.gen';
import type {
  LogCollectorResponse,
  LogexportChange,
  LogexportRoutingRequest,
} from '@api/types.gen';

import { mappingConfig } from './format';

type RoutingIntent = LogexportRoutingRequest & { action?: string };

export async function changeMapping(
  environmentId: number,
  body: LogexportChange
) {
  const { data, status } = await logMappingUpdate({
    query: { environmentId, track: true },
    body,
  });
  const { Operation, ...config } = data;
  if (status === 202 && (!Operation?.ID || !Operation.Revision))
    throw new Error('Saved without confirmation. Refresh collector status.');
  return {
    config: mappingConfig(config),
    pending: status === 202 ? { ...Operation, action: body.Action } : undefined,
  };
}

function confirmed(
  current: LogCollectorResponse | undefined,
  request: RoutingIntent
) {
  if (
    !current ||
    !request.ID ||
    !request.Revision ||
    current.Request?.ID !== request.ID ||
    current.Request.Revision !== request.Revision ||
    current.PendingStop ||
    current.Offline ||
    current.Problem
  )
    return false;
  if (current.SyncState === 'Paused')
    return (
      request.action === 'stop' &&
      current.Paused &&
      (current.External
        ? current.Running &&
          current.AppliedRevision === current.DesiredRevision &&
          (current.AppliedRevision ?? 0) >= request.Revision
        : !current.Running)
    );
  return (
    current.Running &&
    current.SyncState === 'Synced' &&
    current.AppliedRevision === current.DesiredRevision &&
    (current.AppliedRevision ?? 0) >= request.Revision
  );
}

export function RoutingProgress({
  environmentId,
  request,
}: {
  environmentId: number;
  request: RoutingIntent;
}) {
  const status = useQuery({
    queryKey: ['vector-collector', environmentId, request.ID],
    queryFn: async () =>
      (await logCollector({ query: { environmentId, requestId: request.ID } }))
        .data,
    retry: false,
    cacheTime: 0,
    refetchInterval: (data, query) =>
      confirmed(data, request) || query.state.status === 'error' ? false : 4000,
  });
  if (status.isError || (status.data && status.data.Request?.ID !== request.ID))
    return (
      <p role="alert">
        This request cannot be verified. Refresh the collector to check the
        latest revision.
      </p>
    );
  if (confirmed(status.data, request)) return null;
  return (
    <p role="status">
      Revision {request.Revision} saved. Waiting for Vector confirmation.
      Previous routes may still export logs.
    </p>
  );
}
