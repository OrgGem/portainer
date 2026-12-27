import type {
  AdaptiveEvent,
  AdaptiveLimits,
  AdaptiveSample,
  AdaptiveStatus,
  AdaptiveWorkload,
  RuntimepolicyAdaptivePolicy,
  RuntimepolicyRule,
} from '@api/types.gen';

import type { MemoryProtection, MemoryStatus } from './memoryPriority';

// The controller always returns a complete policy and explicit limit values.
// Older servers can omit the structured recovery and rollback fields.
export interface Rule extends Required<RuntimepolicyRule> {
  scope: 'stack' | 'service' | 'container';
  priority: 'critical' | 'high' | 'normal' | 'low' | 'background';
}

export interface Policy extends Required<
  Omit<RuntimepolicyAdaptivePolicy, 'memoryProtection'>
> {
  memoryProtection?: MemoryProtection;
  mode: 'inherit' | 'observe' | 'static' | 'hybrid';
  rules: Rule[];
}

export type Limits = Required<AdaptiveLimits>;

interface Recommendation extends Required<AdaptiveWorkload> {
  current: Limits;
  proposed: Limits;
}

type RecoveryFields = 'recoveries' | 'rollbackPending';

export interface Status
  extends
    Required<Omit<AdaptiveStatus, RecoveryFields | 'memoryProtection'>>,
    Pick<AdaptiveStatus, RecoveryFields> {
  memoryProtection?: MemoryStatus;
  policy: Policy;
  sample: AdaptiveSample &
    Required<Omit<AdaptiveSample, 'memoryPSI' | 'oomKills'>>;
  workloads: Recommendation[];
  history: Required<AdaptiveEvent>[];
}
