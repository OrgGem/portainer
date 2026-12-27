import {
  startOfDay,
  startOfToday,
  subDays,
  subMinutes,
  subSeconds,
} from 'date-fns';

import { dockerContainerLogs } from '@api/sdk.gen';
import type { ContainerlogsLine, ContainerlogsResult } from '@api/types.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';
import { EnvironmentId } from '@/react/portainer/environments/types';
import { withAgentTargetHeader } from '@/react/docker/proxy/queries/utils';

export const MAX_LINES = 5000;

export const RANGES = [
  { id: 'all', label: 'All logs' },
  { id: '5m', label: 'Last 5 minutes', minutes: 5 },
  { id: '15m', label: 'Last 15 minutes', minutes: 15 },
  { id: '1h', label: 'Last hour', minutes: 60 },
  { id: '4h', label: 'Last 4 hours', minutes: 240 },
  { id: '24h', label: 'Last 24 hours', minutes: 1440 },
  { id: 'yesterday', label: 'Yesterday' },
  { id: 'custom', label: 'Custom range' },
] as const;

export type LogFilters = {
  range: (typeof RANGES)[number]['id'];
  /** Value of a datetime-local input, in the browser's time zone */
  from: string;
  until: string;
  keyword: string;
  limit: number;
  context: number;
  order: 'newest' | 'oldest';
};

export const DEFAULT_FILTERS: LogFilters = {
  range: 'all',
  from: '',
  until: '',
  keyword: '',
  limit: 100,
  context: 0,
  order: 'newest',
};

export type LogParams = {
  since?: string;
  until?: string;
  keyword?: string;
  limit: number;
  context?: number;
  order?: 'newest' | 'oldest';
};

export type LogSearchResult = ContainerlogsResult & {
  /** The request that produced the result, to continue from it */
  params: LogParams;
};

export function validateFilters({ range, from, until, limit }: LogFilters) {
  if (!Number.isInteger(limit) || limit < 1 || limit > MAX_LINES) {
    return `Lines must be a number from 1 to ${MAX_LINES}.`;
  }

  if (range === 'custom' && from && until && new Date(until) < new Date(from)) {
    return 'The end of the range must be after its start.';
  }

  return '';
}

// Both ends are inclusive, so an end chosen to the second covers all of it.
function endOfSecond(date: Date) {
  return date.toISOString().replace(/\.\d{3}Z$/, '.999999999Z');
}

export function toLogParams(filters: LogFilters, now = new Date()): LogParams {
  const { range, keyword, limit, context, order } = filters;
  const params: LogParams = { limit };

  if (keyword) {
    params.keyword = keyword;
    params.context = context || undefined;
  }
  if (order === 'oldest') {
    params.order = order;
  }

  const preset = RANGES.find((r) => r.id === range);
  if (preset && 'minutes' in preset) {
    params.since = subMinutes(now, preset.minutes).toISOString();
  } else if (range === 'yesterday') {
    params.since = startOfDay(subDays(now, 1)).toISOString();
    params.until = endOfSecond(subSeconds(startOfToday(), 1));
  } else if (range === 'custom') {
    if (filters.from) {
      params.since = new Date(filters.from).toISOString();
    }
    if (filters.until) {
      params.until = endOfSecond(new Date(filters.until));
    }
  }

  return params;
}

/** New lines can only change the result when nothing closes the range. */
export function canFollow({ range, until, keyword, order }: LogFilters) {
  return (
    !keyword &&
    order === 'newest' &&
    range !== 'yesterday' &&
    !(range === 'custom' && until)
  );
}

export async function searchLogs(
  environmentId: EnvironmentId,
  containerId: string,
  nodeName: string | undefined,
  params: LogParams,
  signal?: AbortSignal
): Promise<LogSearchResult> {
  try {
    const { data } = await dockerContainerLogs({
      path: { environmentId, containerId },
      query: params,
      headers: withAgentTargetHeader(nodeName),
      signal,
    });

    return { ...data, params };
  } catch (e) {
    throw parseAxiosError(e, 'Unable to retrieve container logs');
  }
}

/** The nanosecond before a Docker timestamp, to ask for the lines preceding it. */
export function previousInstant(time: string) {
  const [, seconds, fraction = '', zone] =
    time.match(/^(.+T\d\d:\d\d:\d\d)(?:\.(\d+))?(Z|[+-]\d\d:\d\d)$/) || [];
  if (!seconds) {
    return undefined;
  }

  let millis = Date.parse(`${seconds}${zone}`);
  let nanos = Number(fraction.padEnd(9, '0')) - 1;
  if (nanos < 0) {
    millis -= 1000;
    nanos = 999999999;
  }

  return new Date(millis)
    .toISOString()
    .replace(/\.\d{3}Z$/, `.${String(nanos).padStart(9, '0')}Z`);
}

/** The request for the lines older than the ones shown. */
export function olderParams({ params, lines }: LogSearchResult) {
  const first = lines.find((line) => !params.keyword || line.match);
  const until = first && previousInstant(first.time);

  return until ? { ...params, until } : undefined;
}

/** The request that reads on where a search stopped. */
export function continueParams({
  params,
  next,
  matches,
}: LogSearchResult): LogParams {
  return {
    ...params,
    since: next,
    // Only the first matches are wanted, so ask for the missing ones.
    limit: params.order === 'oldest' ? params.limit - matches : params.limit,
  };
}

/** Appends the result of reading on to what was found before. */
export function mergeResults(
  previous: LogSearchResult,
  following: LogSearchResult
): LogSearchResult {
  const { params } = previous;
  let lines: ContainerlogsLine[] = [
    ...previous.lines,
    ...following.lines.map((line, i) =>
      i === 0 && params.keyword ? { ...line, gap: true } : line
    ),
  ];
  let matches = previous.matches + following.matches;
  const trimmed = params.order !== 'oldest' && matches > params.limit;

  if (trimmed) {
    const positions = lines.flatMap((line, i) =>
      !params.keyword || line.match ? [i] : []
    );
    const first = positions[positions.length - params.limit] ?? 0;
    lines = lines.slice(Math.max(first - (params.context || 0), 0));
    matches = params.limit;
  }

  return {
    ...following,
    params,
    lines,
    matches,
    found: previous.found + following.found,
    scanned: previous.scanned + following.scanned,
    more: previous.more || following.more || trimmed,
    oldest: following.oldest || previous.oldest,
  };
}
