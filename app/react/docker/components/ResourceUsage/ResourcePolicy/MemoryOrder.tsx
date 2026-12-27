import { useState } from 'react';
import {
  ArrowDown,
  ArrowUp,
  GripVertical,
  Lock,
  Plus,
  Trash2,
} from 'lucide-react';

import { scopes } from './policy';
import {
  MemoryItem,
  MemoryRule,
  moveRule,
  ruleKey,
  sortRules,
  targetFor,
  Tier,
  tiers,
} from './memoryPriority';
import styles from './MemoryProtection.module.css';

type Scope = MemoryRule['target']['scope'];

function AddTarget({
  inventory,
  rules,
  onAdd,
}: {
  inventory: MemoryItem[];
  rules: MemoryRule[];
  onAdd: (rule: MemoryRule) => void;
}) {
  const [scope, setScope] = useState<Scope>('container');
  const [target, setTarget] = useState('');
  const value = target.trim();
  const rule: MemoryRule = {
    target: { scope, value },
    tier: 'locked',
    minRunning: 0,
  };
  const duplicate = rules.some((item) => ruleKey(item) === ruleKey(rule));
  const options = Array.from(
    new Set(inventory.map((i) => targetFor(i, scope)).filter(Boolean))
  ).sort();
  return (
    <>
      <div className={styles.picker}>
        <label>
          Target type
          <select
            className="form-control"
            value={scope}
            onChange={(e) => {
              setScope(e.target.value as Scope);
              setTarget('');
            }}
          >
            {Object.entries(scopes).map(([key, label]) => (
              <option key={key} value={key}>
                {label}
              </option>
            ))}
          </select>
        </label>
        <label>
          Workload name
          <input
            className="form-control"
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            maxLength={255}
            list="memory-targets"
            placeholder={
              scope === 'service'
                ? 'project/service'
                : 'Select or enter an exact name'
            }
          />
          <datalist id="memory-targets">
            {options.map((name) => (
              <option key={name} value={name} />
            ))}
          </datalist>
        </label>
        <button
          type="button"
          className="btn btn-default"
          disabled={!value || duplicate || rules.length >= 100}
          onClick={() => {
            onAdd(rule);
            setTarget('');
          }}
        >
          <Plus size={14} /> Add to keep order
        </button>
      </div>
      {duplicate && <small>This target is already in the keep order.</small>}
    </>
  );
}

interface Props {
  rules: MemoryRule[];
  inventory: MemoryItem[];
  matches: MemoryItem[][];
  change: (rules: MemoryRule[]) => void;
}

export function MemoryOrder({ rules, inventory, matches, change }: Props) {
  const [dragging, setDragging] = useState<number>();
  function move(from: number, to: number) {
    const next = moveRule(rules, from, to);
    if (next !== rules) change(next);
  }

  return (
    <section className={styles.order} aria-label="Keep order">
      <strong>Keep order · {rules.length}/100</strong>
      <p>
        Keep the top rows longest. Stop from the bottom, one replica per fresh
        measurement. Drag within a tier or use the arrows.
      </p>
      <div className={styles.protected}>
        <Lock size={15} />
        Host access, active Agent and control Server · Always keep
      </div>
      {rules.map((rule, index) => {
        const { target, tier, minRunning } = rule;
        const { value: name, scope } = target;
        function update(patch: Partial<MemoryRule>) {
          change(
            sortRules(
              rules.map((item, i) =>
                index === i ? { ...item, ...patch } : item
              )
            )
          );
        }
        const live = matches[index].filter((m) => m.state === 'running');
        const protectedCount = matches[index].filter((m) => m.protected).length;
        return (
          <div
            key={ruleKey(rule)}
            className={styles.item}
            onDragOver={(e) => {
              if (dragging !== undefined && rules[dragging]?.tier === tier)
                e.preventDefault();
            }}
            onDrop={(e) => {
              e.preventDefault();
              if (dragging !== undefined) move(dragging, index);
              setDragging(undefined);
            }}
          >
            <div className={styles.name}>
              <span
                className={styles.grip}
                draggable
                onDragStart={(e) => {
                  e.dataTransfer.setData('text/plain', ruleKey(rule));
                  setDragging(index);
                }}
                onDragEnd={() => setDragging(undefined)}
              >
                <GripVertical size={16} />
                {index + 1}
              </span>
              <div>
                <strong>{name}</strong>
                <small>
                  {scopes[scope]}
                  {matches[index].some((m) => m.collector) &&
                    ' · Log collector'}
                </small>
                {protectedCount > 0 && (
                  <small>
                    <Lock size={12} /> {protectedCount} locked by Portainer
                  </small>
                )}
                {matches[index].length ? (
                  <details>
                    <summary>
                      {live.length} running · {matches[index].length} matched
                    </summary>
                    {matches[index].map((m) => (
                      <small key={m.id} title={m.id}>
                        {m.name} · {m.state} · {m.id.slice(0, 12)}
                        {m.protected && ' · Always keep'}
                      </small>
                    ))}
                  </details>
                ) : (
                  <small>No current matches</small>
                )}
              </div>
            </div>
            <label>
              Protection
              <select
                className="form-control"
                aria-label={`Protection for ${name}`}
                value={tier}
                disabled={scope === 'container' && protectedCount > 0}
                onChange={(e) => {
                  const next = e.target.value as Tier;
                  update({
                    tier: next,
                    minRunning: next === 'locked' ? 0 : minRunning,
                  });
                }}
              >
                {Object.entries(tiers).map(([key, label]) => (
                  <option key={key} value={key}>
                    {label}
                  </option>
                ))}
              </select>
            </label>
            <label>
              {scope === 'stack' ? 'Min / service' : 'Min running'}
              <input
                className="form-control"
                type="number"
                aria-label={`Min running for ${name}`}
                value={
                  tier === 'locked' || !Number.isFinite(minRunning)
                    ? ''
                    : minRunning
                }
                disabled={tier === 'locked'}
                placeholder={tier === 'locked' ? 'All' : ''}
                min={0}
                max={scope === 'container' ? 1 : 1000}
                onChange={(e) => update({ minRunning: e.target.valueAsNumber })}
              />
            </label>
            <div className={styles.buttons}>
              {([-1, 1] as const).map((step) => {
                const Arrow = step === 1 ? ArrowDown : ArrowUp;
                const text = `Move ${name} ${step === 1 ? 'down' : 'up'}`;
                return (
                  <button
                    key={step}
                    type="button"
                    className="btn btn-default btn-sm"
                    aria-label={text}
                    title={text}
                    disabled={rules[index + step]?.tier !== tier}
                    onClick={() => move(index, index + step)}
                  >
                    <Arrow size={14} />
                  </button>
                );
              })}
              <button
                type="button"
                className="btn btn-default btn-sm"
                aria-label={`Remove ${name} from keep order`}
                title="Remove from keep order"
                onClick={() => change(rules.filter((_, i) => index !== i))}
              >
                <Trash2 size={14} />
              </button>
            </div>
          </div>
        );
      })}
      <AddTarget
        inventory={inventory}
        rules={rules}
        onAdd={(rule) => change(sortRules([...rules, rule]))}
      />
      <small>
        New rules start at Always keep. Set a minimum of 0 to allow all replicas
        to stop. A project minimum applies separately to each service.
      </small>
    </section>
  );
}
