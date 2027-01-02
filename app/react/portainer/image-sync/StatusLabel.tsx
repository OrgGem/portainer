import { Badge } from '@@/Badge';

const labels = {
  queued: ['muted', 'Queued'],
  running: ['info', 'Running'],
  done: ['success', 'Done'],
  skipped: ['warn', 'Skipped'],
  failed: ['danger', 'Failed'],
  cancelled: ['muted', 'Cancelled'],
} as const;

export function StatusLabel({ status = '' }: { status?: string }) {
  const [type, label] = labels[status as keyof typeof labels] ?? [
    'muted',
    status,
  ];
  return <Badge type={type}>{label}</Badge>;
}
