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

export type {
  AdaptiveEffectivePolicy as EffectivePolicy,
  AdaptivePolicyValues as PolicyValues,
  RuntimepolicyOverrides as HostOverrides,
} from '@api/types.gen';

// The controller always returns a complete policy and explicit limit values.
// Older servers can omit effective limits and structured recovery fields.
export interface Rule extends Required<RuntimepolicyRule> {
  scope: 'stack' | 'service' | 'container';
  priority: 'critical' | 'high' | 'normal' | 'low' | 'background';
}

export interface Policy
  extends
    Required<
      Omit<RuntimepolicyAdaptivePolicy, 'memoryProtection' | 'overrides'>
    >,
    Pick<RuntimepolicyAdaptivePolicy, 'overrides'> {
  memoryProtection?: MemoryProtection;
  mode: 'inherit' | 'observe' | 'static' | 'hybrid';
  rules: Rule[];
}

export type Limits = Required<AdaptiveLimits>;

interface Recommendation extends Required<AdaptiveWorkload> {
  current: Limits;
  proposed: Limits;
}

type OptionalFields = 'recoveries' | 'rollbackPending' | 'effective';

export interface Status
  extends
    Required<Omit<AdaptiveStatus, OptionalFields | 'memoryProtection'>>,
    Pick<AdaptiveStatus, OptionalFields> {
  memoryProtection?: MemoryStatus;
  policy: Policy;
  sample: AdaptiveSample &
    Required<Omit<AdaptiveSample, 'memoryPSI' | 'oomKills'>>;
  workloads: Recommendation[];
  history: Required<AdaptiveEvent>[];
}
