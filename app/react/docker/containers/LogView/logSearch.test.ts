import {
  canFollow,
  continueParams,
  DEFAULT_FILTERS,
  LogFilters,
  LogSearchResult,
  mergeResults,
  olderParams,
  previousInstant,
  toLogParams,
  validateFilters,
} from './logSearch';

const now = new Date(2026, 11, 27, 15, 30);

function params(changes: Partial<LogFilters>) {
  return toLogParams({ ...DEFAULT_FILTERS, ...changes }, now);
}

function result(
  matching: string[],
  changes: Partial<LogSearchResult> = {}
): LogSearchResult {
  return {
    lines: matching.map((text) => ({
      text,
      time: `2026-12-27T10:00:00.00000000${text}Z`,
      stream: 'stdout',
      match: text !== '0',
    })),
    matches: matching.filter((text) => text !== '0').length,
    found: 10,
    scanned: 100,
    more: false,
    partial: false,
    params: { keyword: 'x', limit: 3 },
    ...changes,
  };
}

describe('toLogParams', () => {
  it('asks for the last lines by default', () => {
    expect(params({})).toStrictEqual({ limit: 100 });
  });

  it('counts a preset back from now', () => {
    expect(params({ range: '1h' })).toStrictEqual({
      limit: 100,
      since: new Date(2026, 11, 27, 14, 30).toISOString(),
    });
  });

  it('covers the whole of yesterday', () => {
    const { since, until } = params({ range: 'yesterday' });

    expect(since).toBe(new Date(2026, 11, 26).toISOString());
    expect(until).toBe(
      new Date(2026, 11, 26, 23, 59, 59)
        .toISOString()
        .replace('.000Z', '.999999999Z')
    );
  });

  it('includes the whole last second of a custom range', () => {
    const { since, until } = params({
      range: 'custom',
      from: '2026-12-01T08:00:00',
      until: '2026-12-01T09:00:00',
    });

    expect(since).toBe(new Date(2026, 11, 1, 8).toISOString());
    expect(until).toBe(
      new Date(2026, 11, 1, 9).toISOString().replace('.000Z', '.999999999Z')
    );
  });

  it('sends the lines around matches only with a keyword', () => {
    expect(params({ context: 5 })).toStrictEqual({ limit: 100 });
    expect(
      params({ context: 5, keyword: 'boom', order: 'oldest' })
    ).toStrictEqual({
      limit: 100,
      keyword: 'boom',
      context: 5,
      order: 'oldest',
    });
  });
});

it('follows new lines only while nothing closes the range', () => {
  expect(canFollow(DEFAULT_FILTERS)).toBe(true);
  expect(canFollow({ ...DEFAULT_FILTERS, range: '1h' })).toBe(true);
  expect(canFollow({ ...DEFAULT_FILTERS, keyword: 'a' })).toBe(false);
  expect(canFollow({ ...DEFAULT_FILTERS, order: 'oldest' })).toBe(false);
  expect(canFollow({ ...DEFAULT_FILTERS, range: 'yesterday' })).toBe(false);
  expect(
    canFollow({
      ...DEFAULT_FILTERS,
      range: 'custom',
      until: '2026-12-27T10:00',
    })
  ).toBe(false);
});

it('rejects a wrong line count or a range that ends before it starts', () => {
  expect(validateFilters(DEFAULT_FILTERS)).toBe('');
  expect(validateFilters({ ...DEFAULT_FILTERS, limit: 0 })).not.toBe('');
  expect(validateFilters({ ...DEFAULT_FILTERS, limit: 5001 })).not.toBe('');
  expect(
    validateFilters({
      ...DEFAULT_FILTERS,
      range: 'custom',
      from: '2026-12-02T00:00',
      until: '2026-12-01T00:00',
    })
  ).not.toBe('');
});

it('finds the nanosecond before a Docker timestamp', () => {
  expect(previousInstant('2026-12-27T10:00:00.123456789Z')).toBe(
    '2026-12-27T10:00:00.123456788Z'
  );
  expect(previousInstant('2026-12-27T10:00:00Z')).toBe(
    '2026-12-27T09:59:59.999999999Z'
  );
  expect(previousInstant('2026-12-27T17:00:00.5+07:00')).toBe(
    '2026-12-27T10:00:00.499999999Z'
  );
  expect(previousInstant('')).toBeUndefined();
});

it('asks for the lines before the first match', () => {
  expect(olderParams(result(['0', '2', '3']))).toStrictEqual({
    keyword: 'x',
    limit: 3,
    until: '2026-12-27T10:00:00.000000001Z',
  });
});

describe('continuing a search', () => {
  it('keeps the newest matches with their context', () => {
    const first = result(['0', '1', '2', '3'], {
      partial: true,
      next: 'T',
      params: { keyword: 'x', limit: 3, context: 1 },
    });

    expect(continueParams(first)).toMatchObject({ since: 'T', limit: 3 });

    const merged = mergeResults(first, result(['0', '5']));

    expect(merged.lines.map((l) => l.text)).toStrictEqual([
      '1',
      '2',
      '3',
      '0',
      '5',
    ]);
    expect(merged.lines[3].gap).toBe(true);
    expect(merged.matches).toBe(3);
    expect(merged.found).toBe(20);
    expect(merged.scanned).toBe(200);
    expect(merged.more).toBe(true);
    expect(merged.partial).toBe(false);
  });

  it('asks only for the missing oldest matches', () => {
    const first = result(['1'], {
      next: 'T',
      params: { keyword: 'x', limit: 3, order: 'oldest' },
    });

    expect(continueParams(first).limit).toBe(2);
    expect(mergeResults(first, result(['4', '5'])).matches).toBe(3);
  });
});
