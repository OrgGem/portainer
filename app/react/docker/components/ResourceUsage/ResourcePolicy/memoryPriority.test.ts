import {
  defaultProtection,
  matchRules,
  MemoryItem,
  MemoryRule,
  moveRule,
  previewStop,
  sortRules,
  validateMemory,
} from './memoryPriority';

const defaultRule: MemoryRule = {
  target: { scope: 'stack', value: 'shop' },
  tier: 'priority',
  minRunning: 1,
};
const serviceRule: MemoryRule = {
  ...defaultRule,
  target: { scope: 'service', value: 'shop/api' },
};
const exactRule: MemoryRule = {
  ...defaultRule,
  target: { scope: 'container', value: 'shop-api-1' },
  tier: 'standard',
  minRunning: 0,
};
function replica(name: string, service = 'api'): MemoryItem {
  return {
    name,
    stack: 'shop',
    service,
    state: 'running',
    id: name,
    collector: false,
    protected: false,
    reason: '',
  };
}

test('starts with an empty observation policy and scales thresholds down for a smaller host', () => {
  expect(defaultProtection()).toEqual({
    mode: 'observe',
    thresholdsMiB: {
      standard: 4096,
      priority: 2048,
      lastResort: 1024,
      recoverAbove: 5120,
    },
    recoveryStableSeconds: 60,
    keepOrder: [],
  });
  expect(validateMemory(defaultProtection(4096), 4096)).toBe('');
  expect(validateMemory(defaultProtection(), 5120)).toMatch(
    /below host memory/
  );
  expect(
    validateMemory({ ...defaultProtection(), recoveryStableSeconds: 29 })
  ).toMatch(/Stable recovery/);
  expect(validateMemory({ ...defaultProtection(), mode: 'enforce' })).toMatch(
    /at least one workload/
  );
});

test('validates exact scope and minimum, duplicate names, tier and count', () => {
  function validate(...keepOrder: MemoryRule[]) {
    return validateMemory({ ...defaultProtection(), keepOrder });
  }
  expect(validate(defaultRule, serviceRule, exactRule)).toBe('');
  expect(
    validate({ ...defaultRule, target: { scope: 'service', value: 'api' } })
  ).toMatch(/project\/service/);
  expect(
    validate({ ...exactRule, target: { scope: 'container', value: 'shop*' } })
  ).toMatch(/exact/);
  expect(validate({ ...exactRule, minRunning: 2 })).toMatch(/minimum/);
  expect(validate({ ...serviceRule, minRunning: 0.5 })).toMatch(/minimum/);
  expect(validate(exactRule, exactRule)).toMatch(/duplicates/);
  expect(validate(exactRule, serviceRule)).toMatch(/tier/);
  expect(validate(...Array(101).fill(exactRule))).toMatch(/100/);
});

test('preserves explicit order inside each tier and prevents crossing a tier with a drag or arrow', () => {
  const rules = sortRules([exactRule, defaultRule, serviceRule]);
  expect(rules).toEqual([defaultRule, serviceRule, exactRule]);
  expect(moveRule(rules, 1, 2)).toBe(rules);
  expect(moveRule(rules, 0, -1)).toBe(rules);
  expect(moveRule(rules, 0, 1)).toEqual([serviceRule, defaultRule, exactRule]);
  expect(rules[0]).toBe(defaultRule);
});

test('keeps protected containers locked even by exact name, requires a separate exact collector rule and respects a stack lock', () => {
  const collector = { ...replica('vector'), collector: true };
  const agent = { ...replica('agent'), protected: true };
  const other = { ...replica('other'), stack: '' };
  const inventory = [
    agent,
    collector,
    other,
    replica('shop-api-1'),
    replica('shop-api-2'),
    replica('db', 'db'),
  ];
  const { matches, excluded, unmatched } = matchRules(
    [defaultRule, serviceRule, exactRule],
    inventory
  );
  expect(excluded).toEqual([agent, collector]);
  expect(unmatched).toEqual([other]);
  expect(matches.map((group) => group.map((c) => c.name))).toEqual([
    ['db'],
    ['shop-api-2'],
    ['shop-api-1'],
  ]);
  const locked = matchRules(
    [{ ...defaultRule, tier: 'locked' }, serviceRule, exactRule],
    inventory
  );
  expect(locked.matches[2]).toEqual([]);
  const explicit = matchRules(
    ['agent', 'vector'].map((value) => ({
      ...exactRule,
      target: { scope: 'container', value },
    })),
    inventory
  );
  expect(explicit.matches).toEqual([[], [collector]]);
});

test('checks thresholds, stack floor per service, running state and quarantines before choosing one candidate', () => {
  const inventory = [
    replica('api-a'),
    replica('api-b'),
    replica('worker', 'worker'),
    { ...replica('old', 'worker'), state: 'exited' },
  ];
  const policy = { ...defaultProtection(), keepOrder: [defaultRule] };
  const { matches } = matchRules(policy.keepOrder, inventory);
  expect(previewStop(policy, matches, new Set(), 2049)).toBeUndefined();
  const next = previewStop(policy, matches, new Set(), 2048);
  expect(next?.item.service).toBe('api');
  expect(
    previewStop(policy, matches, new Set([next!.item.id]), 0)
  ).toBeUndefined();
});

test('an exact stop cannot bypass the project minimum when its sibling is unhealthy or held', () => {
  const inventory = [
    replica('shop-api-1'),
    { ...replica('shop-api-2'), healthy: false },
  ];
  const policy = {
    ...defaultProtection(),
    keepOrder: [defaultRule, exactRule],
  };
  const { matches } = matchRules(policy.keepOrder, inventory);
  expect(previewStop(policy, matches, new Set(), 10)).toBeUndefined();
  expect(
    previewStop(
      policy,
      matches,
      new Set(),
      10,
      inventory.map((item) => ({ ...item, healthy: true }))
    )?.item.name
  ).toBe('shop-api-1');
});

test('reports broad rules covering a protected workload or a collector before enabling automatic stops', () => {
  const inventory = [
    { ...replica('vector'), collector: true },
    { ...replica('agent'), protected: true },
  ];
  expect(matchRules([defaultRule], inventory).blocked).toEqual(inventory);
  expect(
    matchRules([{ ...defaultRule, tier: 'locked' }], inventory).blocked
  ).toEqual([]);
});

test('shows protected Agent and Server lock matches while never selecting either for a stop', () => {
  const inventory = ['portainer-agent', 'portainer-server'].map((name) => ({
    ...replica(name),
    protected: true,
  }));
  const keepOrder: MemoryRule[] = inventory.map(({ name }) => ({
    tier: 'locked',
    minRunning: 0,
    target: { scope: 'container', value: name },
  }));
  const result = matchRules(keepOrder, inventory);
  expect(result.matches).toEqual([[inventory[0]], [inventory[1]]]);
  expect(result.excluded).toEqual(inventory);
  expect(result.blocked).toEqual([]);
  expect(
    previewStop(
      { ...defaultProtection(), keepOrder },
      result.matches,
      new Set(),
      0
    )
  ).toBeUndefined();
  const invalid: MemoryRule[] = keepOrder.map((r) => ({
    ...r,
    tier: 'standard',
  }));
  expect(matchRules(invalid, inventory).blocked).toEqual(inventory);
  expect(
    previewStop(
      { ...defaultProtection(), keepOrder: invalid },
      result.matches,
      new Set(),
      0
    )
  ).toBeUndefined();
});
