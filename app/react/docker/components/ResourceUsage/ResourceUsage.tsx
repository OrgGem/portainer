import { useEffect, useRef, useState } from 'react';

import {
  Environment,
  EnvironmentStatus,
} from '@/react/portainer/environments/types';

import { useMetrics } from './useMetrics';
import { MiniMetric } from './MiniMetric';
import { supportsMetrics } from './supportsMetrics';
import { MountUsage } from './types';

export function ResourceUsagePanel({
  environment,
}: {
  environment: Pick<Environment, 'Id' | 'Type' | 'Status'>;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(
    typeof IntersectionObserver === 'undefined'
  );
  useEffect(() => {
    if (!ref.current || typeof IntersectionObserver === 'undefined')
      return undefined;
    const observer = new IntersectionObserver(
      (entries) => {
        const latest = entries[entries.length - 1];
        if (latest) setVisible(latest.isIntersecting);
      },
      { rootMargin: '100px' }
    );
    observer.observe(ref.current);
    return () => observer.disconnect();
  }, [environment.Type]);
  const supported = supportsMetrics(environment);
  const up = environment.Status === EnvironmentStatus.Up;
  const query = useMetrics(environment.Id, supported && up && visible, 30000);

  if (!supported) return null;
  const data = query.isError || !up ? undefined : query.data;
  return (
    <div
      ref={ref}
      className="min-w-[260px] max-w-xl space-y-2 py-2"
      data-cy="resource-usage"
    >
      {!data ? (
        <span className="text-muted text-xs">
          CPU / RAM / Storage:{' '}
          {query.isError || !up ? 'Unavailable' : 'Waiting for sample…'}
        </span>
      ) : (
        <>
          <MiniMetric
            label="CPU"
            metric={data.cpu}
            sampledAt={data.sampledAt}
          />
          <MiniMetric
            label="RAM"
            metric={data.memory}
            sampledAt={data.sampledAt}
          />
          {data.writableLayer && (
            <MiniMetric
              label="Writable layer"
              metric={data.writableLayer}
              sampledAt={data.storageSampledAt || data.sampledAt}
            />
          )}
          {data.mounts[0] && (
            <MountMetric
              mount={data.mounts[0]}
              sampledAt={data.storageSampledAt || data.sampledAt}
            />
          )}
          {data.mounts.length > 1 ? (
            <details>
              <summary className="cursor-pointer text-xs">
                More host filesystems ({data.mounts.length - 1})
              </summary>
              <div className="max-h-64 space-y-3 overflow-y-auto pt-2">
                {data.mounts.slice(1).map((mount) => (
                  <MountMetric
                    key={`${mount.target}:${mount.name}`}
                    mount={mount}
                    sampledAt={data.storageSampledAt || data.sampledAt}
                  />
                ))}
              </div>
              <div className="text-muted pt-1 text-xs">
                Shared filesystem capacity is not a volume quota. Mounts may
                share the same disk; do not add their totals.
              </div>
            </details>
          ) : (
            data.mounts.length === 0 && (
              <div className="text-muted text-xs">
                Host filesystem usage unavailable
              </div>
            )
          )}
          <div
            className="text-muted text-xs"
            title={`${data.source}\n${data.notes.join('\n')}\nStorage: ${data.storageSampledAt ? new Date(data.storageSampledAt).toLocaleTimeString() : 'unavailable'}`}
          >
            {data.state} · {new Date(data.sampledAt).toLocaleTimeString()} ·
            refresh 30s
          </div>
          {data.notes.length > 0 && (
            <div className="text-muted text-xs">{data.notes.join('. ')}</div>
          )}
        </>
      )}
    </div>
  );
}

function MountMetric({
  mount,
  sampledAt,
}: {
  mount: MountUsage;
  sampledAt: string;
}) {
  return (
    <div>
      <div className="break-all text-xs font-medium" title={mount.name}>
        {mount.target}{' '}
        <span className="text-muted font-normal">
          ({mount.type}
          {mount.readOnly ? ', read-only' : ''})
        </span>
      </div>
      <MiniMetric
        label="Filesystem"
        metric={mount.data}
        sampledAt={sampledAt}
      />
      {mount.filesystem && (
        <MiniMetric
          label="Shared filesystem"
          metric={mount.filesystem}
          sampledAt={sampledAt}
        />
      )}
    </div>
  );
}
