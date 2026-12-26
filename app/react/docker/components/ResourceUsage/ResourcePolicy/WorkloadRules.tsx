import { useState } from 'react';
import { Plus, Trash2 } from 'lucide-react';

import { Workload } from '../workloads';

import { NumberField } from './PolicyFields';
import { Rule } from './types';
import { scopes, Target } from './policy';
import styles from './ResourcePolicy.module.css';

function choices(scope: Rule['scope'], rows: Workload[], focus?: Target) {
  const names = new Set<string>();
  if (scope === focus?.scope) names.add(focus.target);
  for (const row of rows) {
    if (scope === 'container') names.add(row.name);
    if (scope === 'stack' && row.project) names.add(row.project);
    if (scope === 'service' && row.project && row.service)
      names.add(`${row.project}/${row.service}`);
  }
  return Array.from(names).sort();
}

export function WorkloadRules({
  rules,
  workloads,
  focus,
  change,
}: {
  rules: Rule[];
  workloads: Workload[];
  focus?: Target;
  change: (rules: Rule[]) => void;
}) {
  const [scope, setScope] = useState<Rule['scope']>(focus?.scope ?? 'stack');
  const [target, setTarget] = useState(focus?.target || '');
  const options = choices(scope, workloads, focus);
  const duplicate = rules.some(
    (rule) => rule.scope === scope && rule.target === target
  );

  function addRule() {
    change([
      ...rules,
      {
        scope,
        target,
        priority: 'normal',
        minCPUPercent: 0,
        maxCPUPercent: 0,
        maxMemoryPercent: 0,
        adopt: false,
      },
    ]);
    setTarget('');
  }

  return (
    <fieldset>
      <legend>Workload rules ({rules.length}/100)</legend>
      <p>
        Container rules take precedence over service rules, then project rules.
        Percentages refer to total host capacity per replica. Use 0 to inherit
        the default. Review existing containers in Observe Only before including
        them in Hybrid. Set a hard memory limit during a planned redeploy for
        workloads with unlimited memory.
      </p>
      <div className={styles.picker}>
        <label>
          Scope
          <select
            className="form-control"
            value={scope}
            onChange={(e) => {
              setScope(e.target.value as Rule['scope']);
              setTarget('');
            }}
          >
            {Object.entries(scopes).map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </select>
        </label>
        <label>
          Workload
          <select
            className="form-control"
            value={target}
            onChange={(e) => setTarget(e.target.value)}
          >
            <option value="">Enter a name manually</option>
            {target && !options.includes(target) && (
              <option value={target}>{target}</option>
            )}
            {options.map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </select>
        </label>
        <button
          type="button"
          className="btn btn-default"
          disabled={duplicate || rules.length >= 100}
          onClick={addRule}
        >
          <Plus size={14} /> Add rule
        </button>
      </div>
      {duplicate && <small>This target already has a rule.</small>}
      {rules.map((rule, index) => {
        function update(patch: Partial<Rule>) {
          change(
            rules.map((item, i) => (index === i ? { ...item, ...patch } : item))
          );
        }
        return (
          <fieldset
            key={index}
            aria-label={`Rule ${index + 1}`}
            className={styles.rule}
          >
            <div className={styles.fields}>
              <label>
                {scopes[rule.scope]}
                <input
                  className="form-control"
                  type="text"
                  value={rule.target}
                  placeholder={
                    rule.scope === 'service' ? 'project/service' : 'Exact name'
                  }
                  required
                  onChange={(e) =>
                    update({ target: e.target.value, adopt: false })
                  }
                />
              </label>
              <label>
                Priority
                <select
                  className="form-control"
                  value={rule.priority}
                  onChange={(e) =>
                    update({ priority: e.target.value as Rule['priority'] })
                  }
                >
                  {['Critical', 'High', 'Normal', 'Low', 'Background'].map(
                    (name) => (
                      <option key={name} value={name.toLowerCase()}>
                        {name}
                      </option>
                    )
                  )}
                </select>
              </label>
              <NumberField
                label="Min CPU (%)"
                value={rule.minCPUPercent}
                set={(minCPUPercent) => update({ minCPUPercent })}
              />
              <NumberField
                label="Max CPU (%)"
                value={rule.maxCPUPercent}
                set={(maxCPUPercent) => update({ maxCPUPercent })}
              />
              <NumberField
                label="Max memory (%)"
                value={rule.maxMemoryPercent}
                set={(maxMemoryPercent) => update({ maxMemoryPercent })}
              />
            </div>
            <div className={styles.row}>
              <label className={styles.check}>
                <input
                  type="checkbox"
                  checked={rule.adopt}
                  onChange={(e) => update({ adopt: e.target.checked })}
                />
                Include matching existing containers in Hybrid tuning
              </label>
              <button
                className="btn btn-default btn-sm"
                type="button"
                onClick={() => change(rules.filter((_, i) => i !== index))}
              >
                <Trash2 size={13} /> Remove rule
              </button>
            </div>
          </fieldset>
        );
      })}
    </fieldset>
  );
}
