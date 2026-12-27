import { Link } from '@@/Link';

import { formatMetric } from '../MiniMetric';
import common from '../Monitoring.module.css';

import { RecoveryNotice } from './RecoveryNotice';
import { Limits, Status } from './types';
import styles from './ResourcePolicy.module.css';

function Summary({ limits }: { limits: Limits }) {
  const cores =
    limits.nanoCPUs > 0
      ? limits.nanoCPUs / 1e9
      : limits.cpuQuota / (limits.cpuPeriod || 100000);
  return (
    <>
      <div>
        {cores > 0 ? formatMetric(cores, 'cores') : 'Unlimited CPU'} ·{' '}
        {limits.cpuShares || 'Default'} shares
      </div>
      <div>
        {limits.memory ? formatMetric(limits.memory, 'bytes') : 'Unlimited'} RAM
        ·{' '}
        {limits.memoryReservation
          ? formatMetric(limits.memoryReservation, 'bytes')
          : 'None'}{' '}
        reserved
      </div>
    </>
  );
}

function workloadType(row: Status['workloads'][number]) {
  if (row.managed) return 'Managed';
  return row.adopted ? 'Adopted' : 'Unmanaged';
}

export function PolicyStatus({ status, id }: { status: Status; id: number }) {
  const { sample, history, workloads } = status;
  const legacyWarning =
    status.recoveries === undefined &&
    status.message?.includes('Recreate recovery pending');
  const unbounded = workloads?.filter(
    ({ adopted, current }) =>
      adopted && current.nanoCPUs <= 0 && current.cpuQuota <= 0
  );
  const available = sample?.pressure && sample.pressure !== 'unavailable';
  return (
    <>
      {status.message && (
        <p role={legacyWarning ? 'alert' : 'status'}>
          {status.message}
          {legacyWarning && (
            <>
              <br />
              Check the original and replacement in Docker. Keep only one
              running and verify its name and networks before retrying.
              Portainer will check both IDs on the next sample.
            </>
          )}
        </p>
      )}
      {!!status.recoveries?.length && (
        <RecoveryNotice recoveries={status.recoveries} endpointId={id} />
      )}
      {status.rollbackPending && (
        <p role="alert">
          <strong>Rollback incomplete.</strong> Other workloads may already have
          their limits restored. Check History for skipped workloads, resolve
          pending recoveries and retry after a healthy host sample.
        </p>
      )}
      {available && (
        <div className={styles.row}>
          <strong>CPU {sample.cpu.toFixed(1)}%</strong>
          <strong>Memory {sample.memory.toFixed(1)}%</strong>
          <strong>
            {formatMetric(sample.availableMiB * 1048576, 'bytes')} available
          </strong>
          {sample.memoryPSI != null && (
            <span>Memory PSI {sample.memoryPSI.toFixed(2)}%</span>
          )}
          {!!sample.oomKills && <span>OOM kills {sample.oomKills}</span>}
          <small>Sampled {new Date(sample.at).toLocaleString()}</small>
        </div>
      )}
      {!!unbounded?.length && (
        <p role="alert">
          <strong>Adopted containers with unlimited CPU</strong>
          {' · '}
          {unbounded.map((row, index) => (
            <span key={row.id}>
              {index > 0 && ', '}
              <Link
                to="docker.containers.container"
                params={{ id: row.id, endpointId: id }}
                data-cy={`unbounded-cpu-${row.id}`}
              >
                {row.name}
              </Link>
            </span>
          ))}
          <br />
          Set a finite CPU limit for each container. Recovery for other adopted
          containers waits for a sample that confirms those limits.
        </p>
      )}
      {!!workloads?.length && (
        <details className={styles.group}>
          <summary>Recommendations ({workloads.length})</summary>
          <p>
            Based on the latest sample and saved policy. A proposed limit may
            still be waiting for consecutive samples or cooldown. Recovery
            depends on available host capacity and workload priority.
          </p>
          <p>
            <strong>Recreate while over budget</strong> keeps a verified
            temporary CPU limit or lowers it to match a tighter rule. Recovery
            waits for a healthy host and available capacity. If Portainer cannot
            verify the limits, it stops the operation before stopping the
            container.
          </p>
          <p>
            <strong>Compose while over budget</strong> checks each running
            replica. Keep CPU and memory at or below the lowest current limits
            across the service, or free capacity before redeploying.
          </p>
          <p>
            <strong>Before Recreate</strong> Portainer checks the original
            container again before stopping it. If its state or policy changes,
            refresh and review the latest settings before retrying. Static and
            Hybrid also check available RAM and reserve capacity for rollback.
          </p>
          <div className={styles.log}>
            <table className={common.table}>
              <thead>
                <tr>
                  <th>Container</th>
                  <th>Priority</th>
                  <th>Current</th>
                  <th>Proposed</th>
                  <th>Reason</th>
                </tr>
              </thead>
              <tbody>
                {workloads.map((row) => (
                  <tr key={row.id}>
                    <td>
                      <Link
                        to="docker.containers.container"
                        params={{ id: row.id, endpointId: id }}
                        data-cy={`policy-container-${row.id}`}
                      >
                        {row.name}
                      </Link>
                      <div className={common.muted}>
                        {[row.stack, row.service, workloadType(row)]
                          .filter(Boolean)
                          .join(' · ')}
                      </div>
                    </td>
                    <td>{row.priority}</td>
                    <td>
                      <Summary limits={row.current} />
                      {(row.managed || row.adopted) &&
                        row.originalCPU != null && (
                          <div className={common.muted}>
                            <div>
                              Original CPU ·{' '}
                              {row.originalCPU > 0
                                ? formatMetric(row.originalCPU / 1e9, 'cores')
                                : 'Unlimited'}
                            </div>
                            <div>
                              Recovery ceiling ·{' '}
                              {row.protectedCPU > 0
                                ? formatMetric(row.protectedCPU / 1e9, 'cores')
                                : 'Not set'}
                            </div>
                          </div>
                        )}
                    </td>
                    <td>
                      <Summary limits={row.proposed} />
                    </td>
                    <td>{row.reason}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </details>
      )}
      {!!history?.length && (
        <details className={styles.group}>
          <summary>History ({history.length})</summary>
          <div className={styles.log}>
            <table className={common.table}>
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Workload</th>
                  <th>Action</th>
                  <th>Details</th>
                </tr>
              </thead>
              <tbody>
                {history.map((event, index) => (
                  <tr key={`${event.at}/${index}`}>
                    <td>{new Date(event.at).toLocaleString()}</td>
                    <td>{event.name || 'Host'}</td>
                    <td>{event.action}</td>
                    <td>{event.message}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </details>
      )}
    </>
  );
}
