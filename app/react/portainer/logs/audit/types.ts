import type { SourceStatus } from '../types';

export const categories = {
  security: 'Security & RBAC',
  settings: 'Settings',
  resource: 'Resource protection',
  deployment: 'Deployment & CI',
  stack: 'Stacks',
  container: 'Containers',
  volume: 'Volumes',
  network: 'Networks',
  infrastructure: 'Infrastructure',
  credential: 'Credentials',
  audit: 'Audit settings',
  read: 'Sensitive reads',
};

export type Source = 'activity' | 'authentication';

export type Destination = {
  id: string;
  enabled: boolean;
  name: string;
  url: string;
  mode: 'dedicated' | 'managed' | 'external';
  profile: string;
  categories: string[];
  authentication: boolean;
  hideIP: boolean;
  environmentId: number;
};

export type Settings = {
  version: number;
  enabled: boolean;
  categories: string[];
  activityDays: number;
  authenticationDays: number;
  quotaMiB: number;
  minFreeMiB: number;
  destinations: Destination[];
};

export type ReplayJob = {
  id: string;
  destinationId: string;
  state: string;
  from: number;
  to: number;
  sent: number;
  error?: string;
};

export type VectorStatus = {
  id: string;
  state: string;
  lastAck?: number;
  lastError?: string;
  sent: number;
  gap?: boolean;
  paused?: boolean;
  retryAt?: number;
  job?: ReplayJob;
  activityLag?: number;
  authenticationPending?: boolean;
  rejected?: number;
  pending?: number;
  oldestPending?: number;
};

export type Status = {
  recording: boolean;
  partial: boolean;
  buffered: number;
  dropped: number;
  usedBytes: number;
  freeBytes: number;
  oldest?: number;
  lastWrite?: number;
  startedAt?: number;
  count: number;
  destinations?: VectorStatus[];
  message?: string;
};

export type Preview = {
  token: string;
  files: number;
  count: number;
  bytes: number;
  unsent: number;
  unknown: boolean;
};

export type Actor = {
  type?: string;
  id?: number;
  name?: string;
};

export type AuditEvent = {
  id: string;
  timestamp: number;
  actor?: Actor;
  initiatedBy?: Actor;
  approvedBy?: Actor;
  executedAs?: Actor;
  environmentId?: number;
  stackId?: number;
  containerId?: string;
  hostId?: string;
  targetType?: string;
  targetId?: string;
  targetName?: string;
  category: string;
  action: string;
  result: string;
  reasonCode?: string;
  origin?: string;
  correlationId?: string;
  parentEventId?: string;
  runId?: string;
  commit?: string;
  revision?: string;
  statusCode?: number;
  durationMs?: number;
  changes?: Record<string, { before?: unknown; after?: unknown }>;
  truncated?: boolean;
  method?: string;
  rateLimited?: boolean;
  suppressedRateLimited?: number;
};

export type AuditPageData = {
  items?: AuditEvent[];
  nextCursor?: string;
  snapshot: string;
  partial?: boolean;
  sourceStatus: SourceStatus;
};
