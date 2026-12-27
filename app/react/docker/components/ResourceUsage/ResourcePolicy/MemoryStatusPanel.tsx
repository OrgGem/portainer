import { Link } from '@@/Link';

import { MemoryStatus, Quarantine } from './memoryPriority';
import styles from './ResourcePolicy.module.css';

export function MemoryStatusPanel({
  status,
  revision,
  id,
  armed,
  blocked,
  release,
}: {
  status: MemoryStatus;
  revision: number;
  id: number;
  armed: boolean;
  blocked: boolean;
  release: (item: Quarantine) => void;
}) {
  const {
    sync,
    appliedRevision,
    incident,
    nextId,
    inventory,
    message,
    quarantines,
  } = status;
  const next = nextId && inventory?.find((m) => m.id === nextId);
  if (sync === 'disabled' && !incident && !quarantines?.length && !message)
    return null;
  return (
    <section className={styles.recovery} aria-label="Memory protection status">
      <div className={styles.row}>
        <strong>
          Memory protection ·{' '}
          {sync === 'applied' && appliedRevision !== revision
            ? 'pending'
            : sync || 'pending'}
        </strong>
        {!!appliedRevision && <span>Applied revision {appliedRevision}</span>}
      </div>
      {incident && <p role="alert">Memory incident active</p>}
      {message && <p>{message}</p>}
      {next && (
        <p>
          Server candidate · {next.name} ({next.id.slice(0, 12)})
        </p>
      )}
      {!!quarantines?.length && (
        <>
          <p>
            Quarantined workloads need manual review. Releasing a workload will
            not start it or restore its restart policy.
          </p>
          <ul className={styles.recoveryList}>
            {quarantines.map((q) => (
              <li key={q.id}>
                <div className={styles.row}>
                  <Link
                    to="docker.containers.container"
                    params={{ endpointId: id, id: q.id }}
                    title={q.id}
                    data-cy={`quarantine-${q.id}`}
                  >
                    {q.name} · {q.id.slice(0, 12)}
                  </Link>
                  <strong>{q.phase}</strong>
                </div>
                <div>{q.reason}</div>
                <div className={styles.row}>
                  <span>
                    Previous restart policy · {q.restartPolicy || 'none'}
                    {q.at && ` · ${new Date(q.at).toLocaleString()}`}
                  </span>
                  <button
                    type="button"
                    className="btn btn-default btn-sm"
                    disabled={blocked || (q.phase !== 'stopped' && armed)}
                    title={
                      armed && q.phase !== 'stopped'
                        ? 'Disable automatic stops before releasing an unconfirmed stop.'
                        : undefined
                    }
                    onClick={() => release(q)}
                  >
                    Release {q.name}
                  </button>
                </div>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  );
}
