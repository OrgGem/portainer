import {
  Environment,
  EnvironmentStatus,
} from '@/react/portainer/environments/types';

import { useMetrics } from './useMetrics';
import { formatMetric, MiniMetric } from './MiniMetric';
import { supportsMetrics } from './supportsMetrics';
import { ContainerUsages, MountUsage, ResourceUsage } from './types';

export function ContainerUsagePanel({
  environment,
  containerId,
}: {
  environment: Pick<Environment, 'Id' | 'Type' | 'Status'>;
  containerId: string;
}) {
  const supported = supportsMetrics(environment);
  const up = environment.Status === EnvironmentStatus.Up;
  // One request returns every container, so all rows share this query.
  const query = useMetrics<ContainerUsages>(
    environment.Id,
    supported && up,
    30000,
    undefined,
    undefined,
    'containers'
  );

  if (!supported) return null;
  const usages = query.isError || !up ? undefined : query.data;
  const data = usages?.containers[containerId];
  return (
    <div className="w-[560px] space-y-1 py-1" data-cy="resource-usage">
      {usages && data ? (
        <Usage data={data} storagePending={usages.storagePending} />
      ) : (
        <span className="text-muted text-xs">
          CPU / RAM / Storage:{' '}
          {query.isError || !up ? 'Unavailable' : 'Waiting for sample…'}
        </span>
      )}
    </div>
  );
}

function Usage({
  data,
  storagePending,
}: {
  data: ResourceUsage;
  storagePending: boolean;
}) {
  const [mount] = data.mounts;
  // A container which could not be inspected has no storage description at all.
  const storageUnknown = !data.writableLayer && !mount;
  const storageAt = data.storageSampledAt || data.sampledAt;
  // Docker sizes only the writable layer and volumes, not bind mounts.
  const layerPending = storagePending && data.writableLayer?.used === null;
  const volumePending =
    storagePending && mount?.type === 'volume' && mount.data.used === null;
  return (
    <div
      title={`${data.source}\n${data.notes.join('\n')}\nSample: ${data.sampledAt}\nStorage: ${data.storageSampledAt || 'unavailable'}`}
    >
      <div className="grid grid-cols-2 gap-3">
        <MiniMetric label="CPU" metric={data.cpu} sampledAt={data.sampledAt} />
        <MiniMetric
          label="RAM"
          metric={data.memory}
          sampledAt={data.sampledAt}
        />
      </div>
      {storageUnknown ? (
        <span className="text-muted text-xs">Storage: unavailable</span>
      ) : (
        <div
          className="grid min-w-0 grid-cols-2 items-center gap-3 pt-1"
          aria-label="Container storage usage"
        >
          {layerPending && (
            <span className="text-muted text-xs">Layer: calculating…</span>
          )}
          {!layerPending && data.writableLayer && (
            <MiniMetric
              compact
              usageOnly
              label="Layer"
              metric={data.writableLayer}
              sampledAt={storageAt}
            />
          )}
          {!layerPending && !data.writableLayer && (
            <span className="text-muted text-xs">Layer unavailable</span>
          )}
          {mount ? (
            <div
              className="flex min-w-0 items-center gap-1"
              title={mountDetails(data.mounts)}
            >
              <div className="min-w-0 flex-1">
                {volumePending ? (
                  <span className="text-muted text-xs">
                    Vol {mount.target}: calculating…
                  </span>
                ) : (
                  <MiniMetric
                    compact
                    usageOnly
                    label={`Vol ${mount.target}`}
                    metric={mount.data}
                    sampledAt={storageAt}
                    description={mountDetails(data.mounts)}
                  />
                )}
              </div>
              {data.mounts.length > 1 && (
                <span className="text-muted shrink-0 text-xs">
                  +{data.mounts.length - 1}
                </span>
              )}
            </div>
          ) : (
            <span className="text-muted text-xs">No volume mounts</span>
          )}
        </div>
      )}
    </div>
  );
}

function mountDetails(mounts: MountUsage[]) {
  return mounts
    .map((mount) =>
      [
        `${mount.target} (${mount.type}${mount.readOnly ? ', read-only' : ''})`,
        mount.name,
        `Volume data: ${formatMetric(mount.data.used, mount.data.unit)}`,
      ]
        .filter(Boolean)
        .join('\n')
    )
    .join('\n\n');
}
