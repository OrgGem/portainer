import { Link } from '@@/Link';

import { Policy } from './types';
import { enforces, modes, ranges } from './policy';
import styles from './ResourcePolicy.module.css';

const descriptions = {
  inherit: 'Use the global container limits. Stop environment tuning.',
  observe: 'Collect samples and recommend changes without updating Docker.',
  static: 'Enforce ceilings when Portainer creates or recreates containers.',
  hybrid:
    'Enforce ceilings and tune eligible running workloads under pressure.',
};

const adjustments = {
  cpuWeights: 'Weight CPU shares by priority',
  cpuQuota: 'Adjust CPU quota within limits',
  memoryReservation: 'Adjust soft memory reservations',
  memoryGrowth: 'Allow memory growth up to the original allocation',
};

export function PolicyFields({
  policy,
  supported,
  change,
}: {
  policy: Policy;
  supported: boolean;
  change: (patch: Partial<Policy>) => void;
}) {
  function field(name: keyof typeof ranges) {
    const [label, min, max] = ranges[name];
    return (
      <NumberField
        key={name}
        label={label}
        min={min}
        max={max}
        value={policy[name]}
        set={(value) => change({ [name]: value })}
      />
    );
  }

  return (
    <>
      <fieldset>
        <legend>Policy mode</legend>
        <div className={styles.grid}>
          {(Object.keys(modes) as Policy['mode'][]).map((mode) => (
            <label
              key={mode}
              className={styles.mode}
              data-active={policy.mode === mode}
            >
              <span>
                <input
                  type="radio"
                  name="policy-mode"
                  aria-label={modes[mode]}
                  checked={policy.mode === mode}
                  disabled={enforces(mode) && !supported}
                  onChange={() => change({ mode })}
                />
                {modes[mode]}
              </span>
              <small>{descriptions[mode]}</small>
            </label>
          ))}
        </div>
      </fieldset>
      <p>
        Save Observe Only and wait for a successful sample on this environment
        before enabling Static or Hybrid. Both modes use the per-container
        limits in{' '}
        <Link
          to="portainer.settings"
          params={{ '#': 'resource-policies' }}
          data-cy="resource-policy-settings"
        >
          Settings → Resource Policies
        </Link>{' '}
        even if global limits are off. Stricter limits apply. Inherit and
        Observe Only leave global enforcement and existing limits in place.
        Recreate can still stop a container in Observe Only.
      </p>
      {!supported && (
        <p role="status">
          Static and Hybrid require a supported Docker host. Use Observe Only to
          review recommendations.
        </p>
      )}
      {policy.mode !== 'inherit' && (
        <>
          <fieldset>
            <legend>Host reserves</legend>
            <div className={styles.grid}>
              {field('reserveCPU')}
              {field('reserveMemory')}
              {field('minAvailableMiB')}
            </div>
          </fieldset>
          <details className={styles.group}>
            <summary>Sampling and pressure thresholds</summary>
            <div className={styles.grid}>
              {field('intervalSeconds')}
              {field('cooldownSeconds')}
              {field('samples')}
              {field('stepPercent')}
            </div>
            <p>
              The sample interval starts after the previous check finishes. The
              CPU step is a percentage of the workload ceiling.
            </p>
            {(['cpuThresholds', 'memoryThresholds'] as const).map((key) => (
              <div className={styles.grid} key={key}>
                {['elevated', 'high', 'critical'].map((level, index) => (
                  <NumberField
                    key={level}
                    label={`${key === 'cpuThresholds' ? 'CPU' : 'Memory'} · ${level} (%)`}
                    value={policy[key][index]}
                    min={1}
                    max={99}
                    set={(value) =>
                      change({
                        [key]: policy[key].map((n, i) =>
                          i === index ? value : n
                        ),
                      })
                    }
                  />
                ))}
              </div>
            ))}
          </details>
          {policy.mode !== 'static' && (
            <details className={styles.group}>
              <summary>
                Live adjustments ·{' '}
                {policy.mode === 'observe' ? 'recommendations only' : 'Hybrid'}
              </summary>
              <p>
                Memory reservations are soft targets. Portainer never lowers a
                running container’s hard memory limit.
              </p>
              <div className={styles.grid}>
                {(Object.keys(adjustments) as (keyof typeof adjustments)[]).map(
                  (key) => (
                    <label key={key} className={styles.check}>
                      <input
                        type="checkbox"
                        checked={policy[key]}
                        onChange={(e) => change({ [key]: e.target.checked })}
                      />
                      {adjustments[key]}
                    </label>
                  )
                )}
              </div>
            </details>
          )}
        </>
      )}
    </>
  );
}

export function NumberField({
  label,
  value,
  min = 0,
  max = 100,
  set,
}: {
  label: string;
  value: number;
  min?: number;
  max?: number;
  set: (value: number) => void;
}) {
  return (
    <label>
      {label}
      <input
        className="form-control"
        type="number"
        required
        min={min}
        max={max}
        value={Number.isFinite(value) ? value : ''}
        aria-invalid={!Number.isInteger(value) || value < min || value > max}
        onChange={(e) => set(e.target.valueAsNumber)}
      />
    </label>
  );
}
