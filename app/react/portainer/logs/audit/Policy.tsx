import { useState } from 'react';

import { Notice, bytes } from './common';
import { categories, Settings, Status } from './types';
import styles from './Audit.module.css';

type Props = { draft: Settings; onChange(change: Partial<Settings>): void };

export function Categories({
  selected,
  onChange,
  requiredAudit = false,
}: {
  selected: string[];
  onChange(next: string[]): void;
  requiredAudit?: boolean;
}) {
  return (
    <div className={styles.checks}>
      {Object.entries(categories).map(([key, label]) => (
        <label key={key}>
          <input
            type="checkbox"
            checked={selected.includes(key)}
            disabled={requiredAudit && key === 'audit'}
            onChange={({ target }) =>
              onChange(
                target.checked
                  ? [...selected, key]
                  : selected.filter((c) => c !== key)
              )
            }
          />
          {label}
        </label>
      ))}
    </div>
  );
}

export function Capture({ draft, onChange }: Props) {
  return (
    <>
      <h3>Activity recording</h3>
      <label className={styles.check}>
        <input
          type="checkbox"
          checked={draft.enabled}
          onChange={(e) => onChange({ enabled: e.target.checked })}
        />
        Record administrative activity
      </label>
      <p>
        Record new events handled by this Portainer Server, including actions on
        Local and Agent environments. Direct Docker commands are outside its
        scope.
      </p>
      <h3>Activity categories</h3>
      <Categories
        selected={draft.categories}
        onChange={(categories) => onChange({ categories })}
        requiredAudit
      />
      <small>
        Audit configuration changes are always included while recording. Keep
        sensitive reads off to reduce volume.
      </small>
      <Notice>
        Authentication logging stays active independently. Turning off activity
        capture preserves retained history and existing forwarding settings.
      </Notice>
      <p>
        Secrets, request bodies and command output are excluded. Queue pressure
        or storage failures may cause gaps. Check recording health for warnings.
      </p>
    </>
  );
}

const limits = {
  authenticationDays: {
    label: 'Authentication retention (days)',
    min: 1,
    max: 365,
  },
  activityDays: { label: 'Activity retention (days)', min: 1, max: 365 },
  quotaMiB: { label: 'Activity storage limit (MiB)', min: 256, max: 65536 },
  minFreeMiB: { label: 'Minimum free space (MiB)', min: 1024, max: 1048576 },
};

export function invalidRetention(draft: Settings) {
  return Object.entries(limits).some(([key, { min, max }]) => {
    const n = draft[key as keyof typeof limits];
    return !Number.isInteger(n) || n < min || n > max;
  });
}

export function Retention({
  draft,
  onChange,
  status,
}: Props & { status?: Status }) {
  return (
    <>
      <h3>Local storage</h3>
      <p>
        Retention includes the current UTC day. The oldest closed files can
        expire earlier if the activity quota is reached.
      </p>
      <div className={styles.inputs}>
        {Object.entries(limits).map(([key, { label, min, max }]) => {
          const value = draft[key as keyof typeof limits];
          return (
            <label key={key}>
              {label}
              <input
                type="number"
                className="form-control"
                min={min}
                max={max}
                required
                aria-invalid={
                  !Number.isInteger(value) || value < min || value > max
                }
                value={value || ''}
                onChange={(e) => onChange({ [key]: Number(e.target.value) })}
              />
              <small>
                {min.toLocaleString()}–{max.toLocaleString()}
              </small>
            </label>
          );
        })}
      </div>
      <div className={styles.quick}>
        {[7, 30, 90, 180, 365].map((days) => (
          <button
            key={days}
            type="button"
            onClick={() => onChange({ activityDays: days })}
          >
            {days} days
          </button>
        ))}
      </div>
      <small>Presets apply to activity only.</small>
      <p>
        Keep at least 5% of disk space free or the reserve above, whichever is
        larger. Authentication files, temporary exports and Vector buffers use
        additional space.
      </p>
      {status && (
        <>
          <div className={styles.row}>
            <strong>{bytes(status.usedBytes)} in use</strong> ·{' '}
            {bytes(status.freeBytes)} free on disk
          </div>
          <Estimate draft={draft} status={status} />
        </>
      )}
      <Notice>
        Host safety takes priority over forwarding. Local cleanup may remove
        records waiting for Vector. Remote storage follows its own retention
        policy.
      </Notice>
    </>
  );
}

function Estimate({ draft, status }: { draft: Settings; status: Status }) {
  const [now] = useState(() => Date.now() / 1000);
  const span = now - (status.oldest || now);
  if (span < 3600 || status.count < 100 || !status.usedBytes || !draft.quotaMiB)
    return (
      <small>
        Insufficient history for a storage estimate. Check again after an hour
        and at least 100 events.
      </small>
    );
  const rate = status.usedBytes / span;
  const required = rate * 86400 * draft.activityDays;
  const quota = draft.quotaMiB * 1024 ** 2;
  return (
    <Notice warning={required > quota}>
      At the recorded rate, {draft.activityDays} days need approximately{' '}
      {bytes(required)}.
      {required > quota &&
        ` The quota may hold only ${(quota / rate / 86400).toFixed(1)} days.`}{' '}
      The estimate includes indexes and changes with traffic.
    </Notice>
  );
}
