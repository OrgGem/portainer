import { HostOverrides, PolicyValues, Policy } from './types';

export const overrideLabels = {
  cpuPercent: 'CPU per container (%)',
  memoryPercent: 'Memory per container (%)',
  buildCPUPercent: 'Build CPU (%)',
  buildMemoryPercent: 'Build memory (%)',
  maxConcurrentBuilds: 'Concurrent builds',
  maxConcurrentDeployments: 'Concurrent deployments',
  deploymentCooldownSeconds: 'Deployment cooldown (s)',
} satisfies Record<keyof HostOverrides, string>;

export const overrideKeys = Object.keys(
  overrideLabels
) as (keyof HostOverrides)[];

export function overrideBounds(key: keyof HostOverrides, global: PolicyValues) {
  return key === 'deploymentCooldownSeconds'
    ? { min: Math.max(1, global[key]), max: 3600 }
    : { min: 1, max: global[key] };
}

export function overrideErrors(
  policy: Policy,
  saved: Policy,
  global: PolicyValues
) {
  const errors: Partial<Record<keyof HostOverrides, string>> = {};
  for (const key of overrideKeys) {
    const value = policy.overrides?.[key];
    // A global limit may have tightened since this value was saved.
    // The server clamps it without blocking unrelated policy changes.
    const { min, max } = overrideBounds(key, global);
    if (
      value &&
      value !== saved.overrides?.[key] &&
      (!Number.isInteger(value) || value < min || value > max)
    ) {
      errors[key] =
        min === max
          ? `Enter ${max} or clear to inherit.`
          : `Enter a whole number from ${min} to ${max} or clear to inherit.`;
    }
  }
  return errors;
}

// Estimate percentages while the admin edits. Reservation counters and
// active limits always come directly from the last server response.
export function previewOverrides(
  policy: Policy,
  global: PolicyValues
): PolicyValues {
  const preview = {
    ...global,
    hostCPUPercent: Math.min(global.hostCPUPercent, 100 - policy.reserveCPU),
    hostMemoryPercent: Math.min(
      global.hostMemoryPercent,
      100 - policy.reserveMemory
    ),
  };
  for (const key of overrideKeys) {
    const value = policy.overrides?.[key];
    if (value) {
      preview[key] =
        key === 'deploymentCooldownSeconds'
          ? Math.max(global[key], value)
          : Math.min(global[key], value);
    }
  }
  preview.cpuPercent = Math.min(preview.cpuPercent, preview.hostCPUPercent);
  preview.memoryPercent = Math.min(
    preview.memoryPercent,
    preview.hostMemoryPercent
  );
  return preview;
}
