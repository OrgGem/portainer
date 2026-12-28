import { formatMetric } from '../MiniMetric';
import common from '../Monitoring.module.css';

import {
  overrideBounds,
  overrideErrors,
  overrideKeys,
  overrideLabels,
  previewOverrides,
} from './hostOverrides';
import { EffectivePolicy, HostOverrides, Policy } from './types';
import styles from './ResourcePolicy.module.css';

interface Props {
  effective: EffectivePolicy;
  policy: Policy;
  previewDraft: boolean;
  errors: ReturnType<typeof overrideErrors>;
  change: (patch: Partial<Policy>) => void;
}

export function EffectiveResourcePolicy({
  effective,
  policy,
  previewDraft,
  errors,
  change,
}: Props) {
  const { global, applied, enforcing, capacity } = effective;
  const editable = policy.mode !== 'inherit';
  const preview = previewDraft
    ? previewOverrides(policy, global)
    : effective.preview;

  function update(key: keyof HostOverrides, value: number) {
    const overrides = { ...policy.overrides };
    if (value) overrides[key] = value;
    else delete overrides[key];
    change({ overrides });
  }

  return (
    <fieldset className={styles.group} data-cy="effective-resource-policy">
      <legend>Effective Resource Policy</legend>
      <div className={common.tools}>
        <span className={styles.badge}>
          {enforcing ? 'Host overrides active' : 'Global settings active'}
        </span>
        <span>Runtime limits {effective.runtimeEnabled ? 'on' : 'off'}</span>
        <span>
          {effective.legacyBuild ? 'Legacy builds' : 'Managed builds'}
        </span>
        <span>
          Deployment controls {effective.deploymentEnabled ? 'on' : 'off'}
        </span>
      </div>
      <p>
        {editable && (
          <>
            Host overrides can lower limits or lengthen the deployment cooldown.
            Leave a field blank or enter 0 to inherit.{' '}
          </>
        )}
        Build memory is a percentage of {global.buildMemoryBasis} host memory.
      </p>
      <div className={common.scroll}>
        <table
          className={`${common.table} ${styles.policyTable}`}
          aria-label="Resource limits"
        >
          <thead>
            <tr>
              <th scope="col">Limit</th>
              <th scope="col">Global</th>
              <th scope="col">Host</th>
              <th scope="col">Effective</th>
              {editable && (
                <th scope="col">
                  {previewDraft ? 'Draft preview' : 'Saved preview'}
                </th>
              )}
            </tr>
          </thead>
          <tbody>
            {(['hostCPUPercent', 'hostMemoryPercent'] as const).map((key) => {
              const cpu = key === 'hostCPUPercent';
              const reserve = cpu ? policy.reserveCPU : policy.reserveMemory;
              return (
                <tr key={key}>
                  <th scope="row">
                    {cpu ? 'Host CPU' : 'Host memory'} budget (%)
                  </th>
                  <td>{global[key]}</td>
                  <td>
                    {editable && Number.isFinite(reserve) ? 100 - reserve : '—'}
                  </td>
                  <td>
                    <strong>{applied[key]}</strong>
                  </td>
                  {editable && <td>{preview[key]}</td>}
                </tr>
              );
            })}
            {overrideKeys.map((key) => (
              <tr key={key}>
                <th scope="row">{overrideLabels[key]}</th>
                <td>{global[key]}</td>
                <td>
                  {editable ? (
                    <>
                      <input
                        type="number"
                        className="form-control"
                        min={0}
                        max={overrideBounds(key, global).max}
                        aria-label={`Host override · ${overrideLabels[key]}`}
                        placeholder="Inherit"
                        value={policy.overrides?.[key] || ''}
                        aria-invalid={!!errors[key]}
                        aria-describedby={
                          errors[key] ? `error-${key}` : undefined
                        }
                        onChange={(e) => update(key, e.target.valueAsNumber)}
                      />
                      {errors[key] && (
                        <p role="alert" id={`error-${key}`}>
                          {errors[key]}
                        </p>
                      )}
                    </>
                  ) : (
                    'Inherit'
                  )}
                </td>
                <td>
                  <strong>{applied[key]}</strong>
                </td>
                {editable && <td>{preview[key]}</td>}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {editable && (
        <p className={common.muted}>
          Effective shows the current configuration. Preview shows how Static
          and Hybrid would combine global limits, host reserves and overrides.
          Observe Only leaves global controls in place.
        </p>
      )}
      {effective.warnings?.map((warning) => (
        <p role="alert" key={warning}>
          {warning}
        </p>
      ))}
      <CapacityTable capacity={capacity} />
    </fieldset>
  );
}

function CapacityTable({
  capacity,
}: {
  capacity: EffectivePolicy['capacity'];
}) {
  function cpu(cores?: number) {
    return cores == null ? '—' : formatMetric(cores, 'cores');
  }
  function memory(mib?: number) {
    return mib == null ? '—' : formatMetric(mib * 1048576, 'bytes');
  }
  return (
    <>
      <div className={styles.row}>
        <strong>Host capacity · saved policy</strong>
        <span className={common.status} data-ok={capacity.fresh}>
          {capacity.fresh ? 'Latest sample' : 'Waiting for fresh data'}
        </span>
      </div>
      <div className={common.scroll}>
        <table className={common.table} aria-label="Host capacity">
          <thead>
            <tr>
              <th scope="col">Resource</th>
              <th scope="col">Total</th>
              <th scope="col">Budget</th>
              <th scope="col">Reserved</th>
              <th scope="col">Remaining</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <th scope="row">CPU</th>
              <td>{cpu(capacity.cpuCores)}</td>
              <td>{cpu(capacity.budgetCPUCores)}</td>
              <td>{cpu(capacity.reservedCPUCores)}</td>
              <td>{cpu(capacity.remainingCPUCores)}</td>
            </tr>
            <tr>
              <th scope="row">Memory</th>
              <td>{memory(capacity.memoryMiB)}</td>
              <td>{memory(capacity.budgetMemoryMiB)}</td>
              <td>{memory(capacity.reservedMemoryMiB)}</td>
              <td>{memory(capacity.remainingMemoryMiB)}</td>
            </tr>
          </tbody>
        </table>
      </div>
      {capacity.availableMiB != null && (
        <p className={common.muted}>
          Available host memory · {memory(capacity.availableMiB)}. Remaining
          memory accounts for the host reserve and minimum available memory.
        </p>
      )}
      {capacity.reason && <p role="status">{capacity.reason}</p>}
    </>
  );
}
