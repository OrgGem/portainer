import type {
  AdaptiveEvent,
  AdaptiveLimits,
  AdaptiveSample,
  AdaptiveStatus,
  AdaptiveWorkload,
  RuntimepolicyAdaptivePolicy,
  RuntimepolicyRule,
} from '@api/types.gen';

// The controller always returns a complete policy and explicit limit values.
// Only the host's optional Linux pressure counters may be absent.
export interface Rule extends Required<RuntimepolicyRule> {
  scope: 'stack' | 'service' | 'container';
  priority: 'critical' | 'high' | 'normal' | 'low' | 'background';
}

export interface Policy extends Required<RuntimepolicyAdaptivePolicy> {
  mode: 'inherit' | 'observe' | 'static' | 'hybrid';
  rules: Rule[];
}

export type Limits = Required<AdaptiveLimits>;

interface Recommendation extends Required<AdaptiveWorkload> {
  current: Limits;
  proposed: Limits;
}

export interface Status extends Required<AdaptiveStatus> {
  policy: Policy;
  sample: AdaptiveSample &
    Required<Omit<AdaptiveSample, 'memoryPSI' | 'oomKills'>>;
  workloads: Recommendation[];
  history: Required<AdaptiveEvent>[];
}
