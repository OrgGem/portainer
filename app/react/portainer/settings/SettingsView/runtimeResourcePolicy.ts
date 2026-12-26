import { boolean, number, object, ref, SchemaOf } from 'yup';

import type { PortainerRuntimeResourcePolicy } from '@api/types.gen';

export type PolicyValues = Required<PortainerRuntimeResourcePolicy>;

export const defaultPolicy: PolicyValues = {
  Enabled: false,
  CPUPercent: 20,
  MemoryPercent: 10,
  HostCPUPercent: 80,
  HostMemoryPercent: 80,
  DiskLimitMiB: 0,
  HostDiskMiB: 0,
  LogSizeMiB: 0,
};

const percentage = number().required().integer().min(1).max(100);
const diskSize = number().required().integer().min(0);

export const policyValidation: SchemaOf<PolicyValues> = object({
  Enabled: boolean().required(),
  CPUPercent: percentage.label('CPU per container'),
  MemoryPercent: percentage.label('Memory per container'),
  HostCPUPercent: percentage
    .label('Host CPU budget')
    .min(ref('CPUPercent'), 'The host CPU budget must cover one container.'),
  HostMemoryPercent: percentage
    .label('Host memory budget')
    .min(
      ref('MemoryPercent'),
      'The host memory budget must cover one container.'
    ),
  DiskLimitMiB: diskSize
    .label('Writable layer per container')
    .max(1048576)
    .test(
      'minimum-size',
      'Enter at least 64 MiB or 0 to disable the quota.',
      (size) => !size || size >= 64
    ),
  HostDiskMiB: diskSize
    .label('Host disk budget')
    .max(16777216)
    .when('DiskLimitMiB', {
      is: 0,
      then: (schema) =>
        schema.max(
          0,
          'Set a per-container quota before setting a host disk budget.'
        ),
      otherwise: (schema) =>
        schema.test(
          'host-budget',
          'The host disk budget must cover one container or be 0.',
          (size, context) => !size || size >= context.parent.DiskLimitMiB
        ),
    }),
  LogSizeMiB: diskSize.label('Log file size').max(1024),
});

// An estimate for an empty host. The daemon may round values and individual
// containers can reserve less than their ceiling.
export function capacityAtFullLimits(values: PolicyValues) {
  const { DiskLimitMiB, HostDiskMiB } = values;
  return Math.floor(
    Math.min(
      values.HostCPUPercent / values.CPUPercent,
      values.HostMemoryPercent / values.MemoryPercent,
      HostDiskMiB && DiskLimitMiB ? HostDiskMiB / DiskLimitMiB : Infinity
    )
  );
}
