import { Link } from '@@/Link';

import { formatMetric } from '../MiniMetric';
import common from '../Monitoring.module.css';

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

export function PolicyStatus({ status, id }: { status: Status; id: number }) {
  const { sample, history, workloads } = status;
  const available = sample?.pressure && sample.pressure !== 'unavailable';
  return (
    <>
      {status.message && <p role="status">{status.message}</p>}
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
      {!!workloads?.length && (
        <details className={styles.group}>
          <summary>Recommendations ({workloads.length})</summary>
          <p>
            Based on the latest sample and saved policy. A proposed limit may
            still be waiting for consecutive samples or cooldown.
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
                        {[
                          row.stack,
                          row.service,
                          row.managed ? 'Managed' : 'Unmanaged',
                        ]
                          .filter(Boolean)
                          .join(' · ')}
                      </div>
                    </td>
                    <td>{row.priority}</td>
                    <td>
                      <Summary limits={row.current} />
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
