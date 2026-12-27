import { validateMemory } from './memoryPriority';
import { Rule, Policy } from './types';

export const modes = {
  inherit: 'Inherit',
  observe: 'Observe Only',
  static: 'Static',
  hybrid: 'Hybrid',
} as const;

export function enforces(mode: Policy['mode']) {
  return mode === 'static' || mode === 'hybrid';
}

export const scopes = {
  stack: 'Compose project',
  service: 'Compose service',
  container: 'Container',
};

export function parseTarget(resource: unknown) {
  if (typeof resource !== 'string') return undefined;
  const [scope, target, extra] = resource.split('/');
  return (scope === 'stack' || scope === 'container') &&
    target &&
    extra === undefined
    ? ({ scope, target } as const)
    : undefined;
}

export type Target = Pick<Rule, 'scope' | 'target'>;

export const ranges = {
  reserveCPU: ['CPU reserve (%)', 10, 90],
  reserveMemory: ['Memory reserve (%)', 10, 90],
  minAvailableMiB: ['Minimum available memory (MiB)', 128, 1048576],
  intervalSeconds: ['Sample interval (s)', 30, 600],
  cooldownSeconds: ['Cooldown (s)', 30, 3600],
  stepPercent: ['CPU step (%)', 1, 25],
  samples: ['Consecutive samples', 2, 10],
} as const;

function valid(value: number, min: number, max: number) {
  return Number.isInteger(value) && value >= min && value <= max;
}

export function validate(policy: Policy, totalMiB?: number) {
  if (policy.memoryProtection) {
    if (policy.mode !== 'hybrid' && policy.memoryProtection.mode === 'enforce')
      return 'Automatic stops require Hybrid mode.';
    const message = validateMemory(policy.memoryProtection, totalMiB);
    if (message) return message;
  }
  for (const field of Object.keys(ranges) as (keyof typeof ranges)[]) {
    const [label, min, max] = ranges[field];
    if (!valid(policy[field], min, max))
      return `${label} must be a whole number from ${min} to ${max}.`;
  }
  if (policy.cooldownSeconds < policy.intervalSeconds)
    return 'Cooldown must be at least as long as the sample interval.';
  for (const levels of [policy.cpuThresholds, policy.memoryThresholds]) {
    if (!levels.every((n, i) => valid(n, 1, 99) && (!i || n > levels[i - 1])))
      return 'Pressure thresholds must increase from elevated to critical. Use whole percentages from 1 to 99.';
  }

  const seen = new Set<string>();
  for (const [index, rule] of policy.rules.entries()) {
    const label = `Rule ${index + 1}`;
    const parts = rule.target.split('/');
    if (
      parts.length !== (rule.scope === 'service' ? 2 : 1) ||
      rule.target.length > 255 ||
      parts.some((part) => !/^[a-zA-Z0-9][a-zA-Z0-9_.-]*$/.test(part))
    )
      return `${label} needs an exact ${rule.scope === 'service' ? 'project/service pair' : 'name'}.`;
    const key = `${rule.scope}/${rule.target}`;
    if (seen.has(key)) return `${label} duplicates an existing target.`;
    seen.add(key);
    if (
      ![rule.minCPUPercent, rule.maxCPUPercent, rule.maxMemoryPercent].every(
        (n) => valid(n, 0, 100)
      )
    )
      return `${label} requires whole percentages from 0 to 100.`;
    if (rule.maxCPUPercent && rule.minCPUPercent > rule.maxCPUPercent)
      return `${label} has a CPU minimum above its maximum.`;
  }
  return '';
}
