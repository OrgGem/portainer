import { Link } from '@@/Link';

import common from '../Monitoring.module.css';

import styles from './ResourcePolicy.module.css';
import { Status } from './types';

interface Props {
  endpointId: number;
  recoveries: NonNullable<Status['recoveries']>;
}

export function RecoveryNotice({ recoveries, endpointId }: Props) {
  return (
    <section className={styles.recovery} aria-label="Recreate recovery">
      <p role="alert">
        <strong>Recreate recovery pending</strong>
        <br />
        Check the container IDs, running state and network connections before
        retrying. Verify which instance should serve traffic to avoid running
        two copies.
      </p>
      <ul className={styles.recoveryList}>
        {recoveries.map((item) => (
          <li key={item.originalId}>
            <div className={common.tools}>
              <strong>{item.name}</strong>
              <span className={common.status}>
                {item.blocksAdmissions
                  ? 'Host-wide · New allocations paused'
                  : 'This workload only'}
              </span>
            </div>
            <div>{item.reason}</div>
            <div className={common.tools}>
              <ContainerLink
                endpointId={endpointId}
                id={item.originalId}
                label="Original"
              />
              {item.replacementId && (
                <ContainerLink
                  endpointId={endpointId}
                  id={item.replacementId}
                  label="Replacement"
                />
              )}
            </div>
          </li>
        ))}
      </ul>
    </section>
  );
}

function ContainerLink({
  endpointId,
  id,
  label,
}: {
  endpointId: number;
  id: string;
  label: string;
}) {
  return (
    <Link
      to="docker.containers.container"
      params={{ endpointId, id }}
      title={id}
      data-cy={`recovery-container-${id}`}
    >
      {label} · {id.slice(0, 12)}
    </Link>
  );
}
