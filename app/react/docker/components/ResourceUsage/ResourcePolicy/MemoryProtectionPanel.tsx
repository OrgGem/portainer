import { useMemo, useState } from 'react';
import { saveAs } from 'file-saver';
import { Download, ShieldCheck } from 'lucide-react';

import { NumberField } from './PolicyFields';
import { MemoryOrder } from './MemoryOrder';
import {
  defaultProtection,
  matchRules,
  MemoryItem,
  MemoryProtection,
  MemoryStatus,
  previewStop,
  Thresholds,
  tiers,
  validateMemory,
} from './memoryPriority';
import styles from './MemoryProtection.module.css';
import policyStyles from './ResourcePolicy.module.css';

type Props = {
  protection?: MemoryProtection;
  status?: MemoryStatus;
  availableMiB?: number;
  totalMiB?: number;
  canArm: boolean;
  change: (value?: MemoryProtection) => void;
};

export function MemoryProtectionPanel({
  protection,
  status,
  availableMiB,
  totalMiB,
  canArm,
  change,
}: Props) {
  const inventory = useMemo(() => status?.inventory || [], [status?.inventory]);
  const { matches, excluded, unmatched } = useMemo(
    () => matchRules(protection?.keepOrder || [], inventory),
    [protection?.keepOrder, inventory]
  );
  const error = protection && validateMemory(protection, totalMiB);
  function patch(update: Partial<MemoryProtection>) {
    if (protection) change({ ...protection, ...update });
  }

  return (
    <fieldset className={styles.panel} data-cy="memory-protection">
      <legend>
        <ShieldCheck size={17} /> Memory protection
      </legend>
      <p>
        Choose which workloads to stop under severe memory pressure. CPU
        priorities do not grant stop permission. Leave unlisted workloads
        untouched.
      </p>
      {!protection ? (
        <button
          type="button"
          className="btn btn-default"
          onClick={() => change(defaultProtection(totalMiB))}
        >
          Configure memory protection
        </button>
      ) : (
        <>
          <div className={policyStyles.row}>
            <label className={policyStyles.check}>
              <input
                type="checkbox"
                checked={protection.mode === 'enforce'}
                disabled={!canArm && protection.mode !== 'enforce'}
                onChange={(e) =>
                  patch({ mode: e.target.checked ? 'enforce' : 'observe' })
                }
              />
              Allow automatic stops in Hybrid
            </label>
            <div className={styles.buttons}>
              <button
                type="button"
                className="btn btn-default btn-sm"
                disabled={!!error}
                onClick={() =>
                  saveAs(
                    new Blob(
                      [
                        JSON.stringify(
                          { ...protection, mode: 'observe' },
                          null,
                          2
                        ),
                      ],
                      { type: 'application/json' }
                    ),
                    'memory-protection-preview.json'
                  )
                }
              >
                <Download size={14} /> Export preview
              </button>
              <button
                type="button"
                className="btn btn-default btn-sm"
                onClick={() => change(undefined)}
              >
                Remove configuration
              </button>
            </div>
          </div>
          {protection.mode === 'enforce' ? (
            <p role="alert">
              Automatic stops interrupt services. Portainer disables restart and
              quarantines the chosen container until you release it manually.
              Stopping Vector interrupts log forwarding while the Agent stays
              online.
            </p>
          ) : (
            <p>
              Preview only. Select Hybrid and explicitly allow stops to apply
              this order. Previous quarantines remain in effect.
            </p>
          )}
          <div className={styles.columns}>
            <MemoryOrder
              rules={protection.keepOrder}
              inventory={inventory}
              matches={matches}
              change={(keepOrder) => patch({ keepOrder })}
            />
            <div className={styles.sidebar}>
              <div>
                <strong>Stop thresholds</strong>
                <p>Host memory available at or below each tier, in MiB.</p>
                {(
                  [
                    'standard',
                    'priority',
                    'lastResort',
                    'recoverAbove',
                  ] as const
                ).map((key: keyof Thresholds) => (
                  <NumberField
                    key={key}
                    label={
                      key === 'recoverAbove'
                        ? 'Recover above (MiB)'
                        : `${tiers[key]} (MiB)`
                    }
                    min={1}
                    max={totalMiB || Number.MAX_SAFE_INTEGER}
                    value={protection.thresholdsMiB[key]}
                    set={(n) =>
                      patch({
                        thresholdsMiB: {
                          ...protection.thresholdsMiB,
                          [key]: n,
                        },
                      })
                    }
                  />
                ))}
                <NumberField
                  label="Stable recovery (s)"
                  min={30}
                  max={3600}
                  value={protection.recoveryStableSeconds}
                  set={(recoveryStableSeconds) =>
                    patch({ recoveryStableSeconds })
                  }
                />
              </div>
              {!error && (
                <Simulation
                  key={JSON.stringify(protection)}
                  policy={protection}
                  matches={matches}
                  inventory={inventory}
                  availableMiB={availableMiB}
                  quarantines={status?.quarantines || []}
                />
              )}
            </div>
          </div>
          <p>
            Protection takes precedence. For other rules, exact containers come
            before services and then projects. Select a registered Vector
            collector by its own container name. Keep SSH, VPN and remote access
            dependencies protected.
          </p>
          <details>
            <summary>
              Inventory exclusions · {excluded.length} protected or restricted ·{' '}
              {unmatched.length} unmatched
            </summary>
            {!inventory.length && (
              <p>
                Waiting for the policy inventory. Save in preview mode first.
              </p>
            )}
            <ul className={styles.targets}>
              {[...excluded, ...unmatched].map((w) => (
                <li key={w.id} title={w.id}>
                  {w.name} ·{' '}
                  {w.reason ||
                    (w.protected
                      ? 'Protected'
                      : w.collector
                        ? 'Exact collector rule required'
                        : 'No rule')}
                </li>
              ))}
            </ul>
          </details>
        </>
      )}
    </fieldset>
  );
}

function Simulation({
  policy,
  inventory,
  matches,
  availableMiB,
  quarantines,
}: {
  policy: MemoryProtection;
  inventory: MemoryItem[];
  matches: MemoryItem[][];
  availableMiB?: number;
  quarantines: MemoryStatus['quarantines'];
}) {
  const max = policy.thresholdsMiB.recoverAbove;
  const [sample, setSample] = useState(
    availableMiB ?? policy.thresholdsMiB.standard
  );
  const [stopped, setStopped] = useState<string[]>([]);
  const [waiting, setWaiting] = useState(false);
  const [vectorDown, setVectorDown] = useState(false);
  const [offline, setOffline] = useState(false);
  const collectors = matches.flat().filter((m) => m.collector);
  const excluded = new Set([
    ...stopped,
    ...quarantines.map((q) => q.id),
    ...(vectorDown ? collectors.map((m) => m.id) : []),
  ]);
  const next = previewStop(policy, matches, excluded, sample, inventory);

  function decision() {
    if (offline) return 'Actions paused until the Agent reconnects.';
    if (waiting) return 'Select the next memory reading, then confirm it.';
    if (sample > policy.thresholdsMiB.recoverAbove)
      return `No further stops needed. Recovery requires ${policy.recoveryStableSeconds} seconds above the recovery threshold.`;
    if (sample > policy.thresholdsMiB.standard)
      return 'No further stops needed.';
    if (!next) return 'No eligible replica at this threshold.';
    return `Next to stop · ${next.item.name}`;
  }

  return (
    <div className={styles.simulation}>
      <strong>Pressure simulator</strong>
      <p>
        Preview with the latest inventory. No Docker changes. Portainer verifies
        container IDs, replica health and free memory before each real stop.
      </p>
      <label>
        Available memory · {sample.toLocaleString()} MiB
        <input
          type="range"
          min={0}
          max={Math.max(availableMiB || 0, max + 1)}
          step={1}
          value={sample}
          onChange={(e) => setSample(e.target.valueAsNumber)}
        />
      </label>
      {collectors.length > 0 && (
        <label className={policyStyles.check}>
          <input
            type="checkbox"
            checked={vectorDown}
            onChange={(e) => setVectorDown(e.target.checked)}
          />
          Simulate Vector outage
        </label>
      )}
      <label className={policyStyles.check}>
        <input
          type="checkbox"
          checked={offline}
          onChange={(e) => {
            setOffline(e.target.checked);
            if (!e.target.checked) setWaiting(true);
          }}
        />
        Simulate Agent disconnect
      </label>
      {vectorDown && !offline && (
        <small>Vector offline · Agent still connected</small>
      )}
      <p role="status">{decision()}</p>
      <button
        className="btn btn-default btn-sm"
        type="button"
        disabled={offline || (!waiting && !next)}
        onClick={() => {
          if (!waiting && next) setStopped([...stopped, next.item.id]);
          setWaiting(!waiting);
        }}
      >
        {waiting ? 'Confirm new sample' : 'Simulate one stop'}
      </button>
      <button
        className="btn btn-link btn-sm"
        type="button"
        onClick={() => {
          setSample(availableMiB ?? policy.thresholdsMiB.standard);
          setStopped([]);
          setWaiting(false);
          setOffline(false);
          setVectorDown(false);
        }}
      >
        Reset simulation
      </button>
      <small>Simulated stops · {stopped.length}</small>
    </div>
  );
}
