import type {
  AdaptiveMemoryItem,
  AdaptiveMemoryStatus,
  AdaptiveQuarantineStatus,
  MemorypriorityPolicy,
  MemorypriorityRule,
  MemorypriorityThresholds,
} from '@api/types.gen';

import type { Rule } from './types';

export const tiers = {
  locked: 'Always keep',
  lastResort: 'Last resort',
  priority: 'Priority',
  standard: 'Standard',
} as const;

export type Tier = keyof typeof tiers;
export type Thresholds = MemorypriorityThresholds;

export interface MemoryRule extends MemorypriorityRule {
  target: { scope: Rule['scope']; value: string };
  tier: Tier;
}

export interface MemoryProtection extends MemorypriorityPolicy {
  mode: 'observe' | 'enforce';
  keepOrder: MemoryRule[];
}

export type MemoryItem = Required<Omit<AdaptiveMemoryItem, 'healthy'>> & {
  healthy?: boolean;
};

export type Quarantine = Required<AdaptiveQuarantineStatus>;

export interface MemoryStatus extends Required<
  Omit<AdaptiveMemoryStatus, 'inventoryToken'>
> {
  inventoryToken?: string;
  inventory: MemoryItem[];
  quarantines: Quarantine[];
}

export function defaultProtection(totalMiB?: number): MemoryProtection {
  const unit = Math.max(
    1,
    Math.min(1024, Math.floor((totalMiB || 32768) / 32))
  );
  return {
    mode: 'observe',
    thresholdsMiB: {
      standard: unit * 4,
      priority: unit * 2,
      lastResort: unit,
      recoverAbove: unit * 5,
    },
    recoveryStableSeconds: 60,
    keepOrder: [],
  };
}

export function ruleKey({ target }: MemoryRule) {
  return `${target.scope}/${target.value}`;
}

const order = Object.keys(tiers) as Tier[];

export function sortRules(rules: MemoryRule[]) {
  return [...rules].sort(
    (a, b) => order.indexOf(a.tier) - order.indexOf(b.tier)
  );
}

export function moveRule(rules: MemoryRule[], from: number, to: number) {
  if (!rules[from] || rules[from].tier !== rules[to]?.tier || from === to)
    return rules;
  const updated = [...rules];
  updated.splice(from, 1);
  updated.splice(to, 0, rules[from]);
  return updated;
}

export function validateMemory(
  { thresholdsMiB, recoveryStableSeconds, keepOrder, mode }: MemoryProtection,
  totalMiB?: number
) {
  const { standard, priority, lastResort, recoverAbove } = thresholdsMiB;
  if (
    ![lastResort, priority, standard, recoverAbove].every(
      Number.isSafeInteger
    ) ||
    !(
      0 < lastResort &&
      lastResort < priority &&
      priority < standard &&
      standard < recoverAbove &&
      recoverAbove <= 2 ** 30
    )
  )
    return 'Use increasing positive whole MiB values from Last resort to Priority, Standard and Recovery.';
  if (totalMiB && recoverAbove >= totalMiB)
    return 'The recovery threshold must be below host memory.';
  if (
    !Number.isInteger(recoveryStableSeconds) ||
    recoveryStableSeconds < 30 ||
    recoveryStableSeconds > 3600
  )
    return 'Stable recovery must be between 30 and 3,600 whole seconds.';
  if (keepOrder.length > 100) return 'Use at most 100 memory protection rules.';
  const seen = new Set<string>();
  for (const [index, rule] of keepOrder.entries()) {
    const { scope, value } = rule.target;
    const parts = value.split('/');
    const label = `Memory rule ${index + 1}`;
    if (
      value.length > 255 ||
      parts.length !== (scope === 'service' ? 2 : 1) ||
      parts.some((part) => !/^[a-zA-Z0-9][a-zA-Z0-9_.-]*$/.test(part))
    )
      return `${label} needs an exact ${scope === 'service' ? 'project/service pair' : 'name'}.`;
    const key = ruleKey(rule);
    if (seen.has(key)) return `${label} duplicates an existing target.`;
    seen.add(key);
    const max = scope === 'container' ? 1 : 1000;
    if (
      !Number.isInteger(rule.minRunning) ||
      rule.minRunning < 0 ||
      rule.minRunning > max
    )
      return `${label} needs a whole minimum from 0 to ${max}.`;
    if (
      index &&
      order.indexOf(rule.tier) < order.indexOf(keepOrder[index - 1].tier)
    )
      return 'Group memory rules by protection tier.';
  }
  if (mode === 'enforce' && !keepOrder.some((r) => r.tier !== 'locked'))
    return 'Select at least one workload eligible for automatic stops, or turn off automatic stops.';
  return '';
}

export function targetFor(item: MemoryItem, scope: Rule['scope']) {
  if (scope === 'service')
    return item.stack && item.service ? `${item.stack}/${item.service}` : '';
  return scope === 'stack' ? item.stack : item.name.replace(/^\//, '');
}

// Preview only. A signed inventory and a new pressure check still have to
// confirm the selected Docker ID, generation and replica floor at execution.
export function matchRules(rules: MemoryRule[], inventory: MemoryItem[]) {
  const indices = new Map(rules.map((r, i) => [ruleKey(r), i]));
  const matches = rules.map(() => [] as MemoryItem[]);
  const excluded: MemoryItem[] = [];
  const blocked: MemoryItem[] = [];
  const unmatched: MemoryItem[] = [];
  for (const item of inventory) {
    const candidates = (['container', 'service', 'stack'] as const)
      .map((scope) => indices.get(`${scope}/${targetFor(item, scope)}`))
      .filter((index): index is number => index !== undefined);
    const locked = candidates.filter((i) => rules[i].tier === 'locked');
    const winner = locked.length ? Math.min(...locked) : candidates[0];
    if (
      item.protected ||
      (item.collector && rules[winner]?.target.scope !== 'container')
    ) {
      // A management container can match a keep rule for display while
      // remaining excluded from every stop decision.
      if (item.protected && locked.length) matches[winner].push(item);
      else if (winner !== undefined && !locked.length) blocked.push(item);
      excluded.push(item);
    } else if (winner === undefined) unmatched.push(item);
    else matches[winner].push(item);
  }
  return { matches, excluded, unmatched, blocked };
}

// Keep floors from less specific rules too. A named replica may be the
// last healthy instance of a service with a project-wide minimum.
export function previewStop(
  { keepOrder, thresholdsMiB }: MemoryProtection,
  matches: MemoryItem[][],
  stopped: Set<string>,
  availableMiB: number,
  inventory: MemoryItem[] = matches.flat()
) {
  const running = new Map<string, number>();
  for (const item of inventory) {
    const service = targetFor(item, 'service');
    if (
      service &&
      item.state === 'running' &&
      item.healthy !== false &&
      !stopped.has(item.id)
    )
      running.set(service, (running.get(service) ?? 0) + 1);
  }
  const floors = new Map(keepOrder.map((r) => [ruleKey(r), r.minRunning]));
  function eligible(item: MemoryItem) {
    const service = targetFor(item, 'service');
    const min = Math.max(
      floors.get(`service/${service}`) || 0,
      floors.get(`stack/${item.stack}`) || 0
    );
    return (
      !item.protected &&
      item.state === 'running' &&
      !stopped.has(item.id) &&
      !floors.get(`container/${targetFor(item, 'container')}`) &&
      (min === 0 || (running.get(service) || 0) > min)
    );
  }
  for (let i = keepOrder.length - 1; i >= 0; i--) {
    const { tier } = keepOrder[i];
    if (
      tier !== 'locked' &&
      availableMiB >= 0 &&
      availableMiB <= thresholdsMiB[tier]
    ) {
      const item = matches[i].find(eligible);
      if (item) return { index: i, item };
    }
  }
  return undefined;
}
