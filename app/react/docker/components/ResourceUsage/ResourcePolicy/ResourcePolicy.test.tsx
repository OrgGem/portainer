import {
  render,
  screen,
  waitFor,
  fireEvent,
  act,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';
import { vi } from 'vitest';

import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';

import { confirm } from '@@/modals/confirm';

import { ResourcePolicy } from './ResourcePolicy';
import { useResourcePolicy } from './useResourcePolicy';
import { defaultProtection } from './memoryPriority';
import { mockStatus } from './mockStatus';
import { validate } from './policy';
import { EffectivePolicy, Status } from './types';

vi.mock('@@/modals/confirm', () => ({ confirm: vi.fn() }));
vi.mock('@uirouter/react', async (original: () => Promise<object>) => ({
  ...(await original()),
  useCurrentStateAndParams: () => ({ params: { resource: 'stack/store' } }),
}));

const url = '/api/endpoints/1/resource-policy';

const globalLimits = {
  cpuPercent: 15,
  memoryPercent: 30,
  hostCPUPercent: 65,
  hostMemoryPercent: 90,
  buildCPUPercent: 45,
  buildMemoryPercent: 60,
  buildMemoryBasis: 'available',
  maxConcurrentBuilds: 2,
  maxConcurrentDeployments: 3,
  deploymentCooldownSeconds: 60,
} as const;

const effective: EffectivePolicy = {
  global: globalLimits,
  applied: globalLimits,
  preview: { ...globalLimits, hostMemoryPercent: 80 },
  runtimeEnabled: true,
  deploymentEnabled: true,
  legacyBuild: false,
  enforcing: false,
  capacity: {
    cpuCores: 4,
    memoryMiB: 4096,
    budgetCPUCores: 2.6,
    budgetMemoryMiB: 3072,
    reservedCPUCores: 0.6,
    reservedMemoryMiB: 3072,
    remainingCPUCores: 2,
    remainingMemoryMiB: 0,
    availableMiB: 1536,
    reason: 'Insufficient memory for another deployment.',
    fresh: true,
  },
};

function Panel() {
  const source = useResourcePolicy(1, true, 30000);
  return (
    <>
      <button type="button" onClick={() => source.query.refetch()}>
        Refresh host fixture
      </button>
      <ResourcePolicy
        id={1}
        source={source}
        workloads={[
          {
            id: '123',
            name: 'db-1',
            project: 'store',
            service: 'db',
            state: 'running',
            usage: null,
          },
        ]}
      />
    </>
  );
}

async function setup(status: Partial<Status> = {}) {
  const writes: unknown[] = [];
  let current = { ...mockStatus, ...status };
  server.use(
    http.get('/api/settings', () =>
      HttpResponse.json({
        RuntimeResourcePolicy: {
          Enabled: false,
          CPUPercent: 15,
          HostCPUPercent: 65,
          MemoryPercent: 30,
          HostMemoryPercent: 90,
        },
      })
    ),
    http.get(url, () => HttpResponse.json(current)),
    http.put(url, async ({ request }) => {
      const change = (await request.json()) as {
        policy: Status['policy'];
        releaseId?: string;
      };
      writes.push(change);
      if (change.releaseId && current.memoryProtection) {
        current = {
          ...current,
          revision: 8,
          memoryProtection: {
            ...current.memoryProtection,
            quarantines: current.memoryProtection.quarantines.filter(
              (q) => q.id !== change.releaseId
            ),
          },
        };
      } else current = { ...current, ...change, revision: 8 };
      return HttpResponse.json(current);
    }),
    http.post(`${url}/rollback`, async ({ request }) => {
      writes.push(await request.json());
      current = { ...mockStatus, revision: 8 };
      return HttpResponse.json(current);
    })
  );
  const View = withUserProvider(withTestQueryProvider(withTestRouter(Panel)));
  render(<View />);
  await screen.findByText('Save policy');
  return {
    user: userEvent.setup(),
    writes,
    save: screen.getByText('Save policy'),
  };
}

test('preselects the linked project, allows explicit service rules in Observe Only and saves one revision', async () => {
  const { user, writes, save } = await setup();
  expect(screen.getByRole('radio', { name: 'Observe Only' })).toBeChecked();
  expect(
    screen.getByText(/Recreate can still stop a container in Observe Only/)
  ).toBeVisible();
  expect(screen.getByRole('combobox', { name: 'Workload' })).toHaveValue(
    'store'
  );
  expect(save).toBeDisabled();
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Scope' }),
    'service'
  );
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Workload' }),
    'store/db'
  );
  await user.click(screen.getByText('Add rule'));
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Priority' }),
    'high'
  );
  expect(writes).toEqual([]);
  await user.click(save);
  expect(await screen.findByText('Revision 8')).toBeVisible();
  expect(writes).toEqual([
    {
      revision: 7,
      policy: {
        ...mockStatus.policy,
        rules: [
          {
            scope: 'service',
            target: 'store/db',
            priority: 'high',
            adopt: false,
            minCPUPercent: 0,
            maxCPUPercent: 0,
            maxMemoryPercent: 0,
          },
        ],
      },
    },
  ]);
  expect(save).toBeDisabled();
});

test('rejects an unsafe reserve and blocks enforcing modes on unsupported hosts', async () => {
  const { user, writes, save } = await setup({ supported: false });
  expect(screen.getByRole('radio', { name: 'Hybrid' })).toBeDisabled();
  expect(screen.getByRole('radio', { name: 'Static' })).toBeDisabled();
  const reserve = screen.getByLabelText('CPU reserve (%)');
  fireEvent.change(reserve, { target: { value: '9' } });
  expect(save).toBeDisabled();
  expect(screen.getByText(/whole number from 10 to 90/)).toBeVisible();
  await user.click(screen.getByText('Discard edits'));
  expect(reserve).toHaveValue(20);
  expect(writes).toEqual([]);
});

test('requires confirmation for Hybrid before writing', async () => {
  const { user, writes, save } = await setup();
  vi.mocked(confirm).mockResolvedValueOnce(false).mockResolvedValueOnce(true);
  await user.click(screen.getByRole('radio', { name: 'Hybrid' }));
  await user.click(save);
  expect(writes).toEqual([]);
  await user.click(save);
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(await screen.findByText('Policy updated · Hybrid')).toBeVisible();
});

test('shows the proposed limit and history then confirms rollback and returns to Observe Only', async () => {
  const limits = {
    nanoCPUs: 0,
    cpuPeriod: 100000,
    cpuQuota: 80000,
    cpuShares: 512,
    memory: 0,
    memoryReservation: 0,
    memorySwap: 0,
  };
  const { user, writes } = await setup({
    policy: { ...mockStatus.policy, mode: 'hybrid' },
    canRollback: true,
    history: [
      {
        at: mockStatus.sample.at,
        name: 'db-1',
        action: 'applied',
        message: 'Adjusted quota',
      },
    ],
    workloads: [
      {
        id: '123',
        name: 'db-1',
        stack: 'store',
        service: 'db',
        priority: 'low',
        managed: true,
        adopted: false,
        originalCPU: 1000000000,
        protectedCPU: 800000000,
        current: limits,
        proposed: { ...limits, cpuQuota: 60000 },
        reason: 'Sustained pressure',
      },
    ],
  });
  vi.mocked(confirm).mockResolvedValueOnce(true);
  await user.click(screen.getByText('Recommendations (1)'));
  expect(screen.getByText('Recreate while over budget')).toBeVisible();
  expect(screen.getByText('Compose while over budget')).toBeVisible();
  expect(
    screen.queryByText('Adopted containers with unlimited CPU')
  ).not.toBeInTheDocument();
  expect(screen.getByText(/0.60 cores/)).toBeVisible();
  expect(screen.getByText('Original CPU · 1.00 cores')).toBeVisible();
  expect(screen.getByText('Recovery ceiling · 0.80 cores')).toBeVisible();
  await user.click(screen.getByText('History (1)'));
  expect(screen.getByText('Adjusted quota')).toBeVisible();
  await user.click(screen.getByText('Roll back adjustments'));
  expect(
    await screen.findByText('Policy updated · Observe Only')
  ).toBeVisible();
  expect(writes).toEqual([{ revision: 7 }]);
  expect(screen.queryByText('Roll back adjustments')).not.toBeInTheDocument();
});

test('validates intervals, increasing thresholds and exact scoped targets', () => {
  const { policy } = mockStatus;
  const rule = {
    scope: 'container',
    target: 'web',
    priority: 'normal',
    adopt: false,
    minCPUPercent: 10,
    maxCPUPercent: 15,
    maxMemoryPercent: 20,
  } as const;
  expect(validate({ ...policy, intervalSeconds: 29 })).toMatch(/30/);
  expect(validate({ ...policy, intervalSeconds: 300 })).toMatch(/Cooldown/);
  expect(validate({ ...policy, cpuThresholds: [90, 88, 95] })).toMatch(
    /thresholds/
  );
  expect(validate({ ...policy, rules: [rule] })).toBe('');
  expect(validate({ ...policy, rules: [rule, rule] })).toMatch(/duplicates/);
  expect(validate({ ...policy, rules: [{ ...rule, target: 'we*' }] })).toMatch(
    /exact/
  );
  expect(
    validate({ ...policy, rules: [{ ...rule, minCPUPercent: 21 }] })
  ).toMatch(/minimum/);
});

test('requires a sample from this environment before enforcement and supports explicit takeover in Observe Only', async () => {
  const { user, writes, save } = await setup({ ownerId: 8 });
  vi.mocked(confirm).mockResolvedValueOnce(true);
  await user.click(screen.getByRole('radio', { name: 'Hybrid' }));
  expect(save).toBeDisabled();
  await user.click(screen.getByRole('radio', { name: 'Observe Only' }));
  expect(save).toBeEnabled();
  expect(writes).toEqual([]);
  await user.click(save);
  expect(await screen.findByText('Revision 8')).toBeVisible();
  expect(writes).toEqual([{ revision: 7, policy: mockStatus.policy }]);
});

test('previews the stricter global ceilings and preserves edits through Inherit', async () => {
  const { user } = await setup();
  expect(await screen.findByText(/CPU ≤ 65%/)).toBeVisible();
  expect(screen.getByText(/Memory ≤ 80%/)).toBeVisible();
  expect(
    screen.getByText(/New container ceilings · CPU 15% · Memory 30%/)
  ).toBeVisible();
  await user.click(screen.getByText('Add rule'));
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Priority' }),
    'critical'
  );
  fireEvent.change(screen.getByLabelText('CPU reserve (%)'), {
    target: { value: '60' },
  });
  expect(screen.getByText(/CPU ≤ 40%/)).toBeVisible();
  await user.click(screen.getByRole('radio', { name: 'Inherit' }));
  expect(screen.queryByRole('combobox', { name: 'Priority' })).toBeNull();
  await user.click(screen.getByRole('radio', { name: 'Observe Only' }));
  expect(screen.getByRole('combobox', { name: 'Priority' })).toHaveValue(
    'critical'
  );
  expect(screen.getByLabelText('CPU reserve (%)')).toHaveValue(60);
});

test('keeps the effective limits separate from host overrides in Observe Only', async () => {
  const { user, writes, save } = await setup({
    effective: {
      ...effective,
      preview: { ...effective.preview, buildCPUPercent: 25 },
    },
    policy: { ...mockStatus.policy, overrides: { buildCPUPercent: 25 } },
  });
  const limits = within(screen.getByRole('table', { name: 'Resource limits' }));
  const build = within(limits.getByRole('row', { name: /Build CPU/ }));
  expect(build.getAllByRole('cell').map((cell) => cell.textContent)).toEqual([
    '45',
    '',
    '45',
    '25',
  ]);
  expect(build.getByRole('spinbutton')).toHaveValue(25);
  expect(screen.getByText(/percentage of available host memory/)).toBeVisible();
  const capacity = within(screen.getByRole('table', { name: 'Host capacity' }));
  const memory = within(capacity.getByRole('row', { name: /Memory/ }));
  expect(memory.getAllByRole('cell').map((cell) => cell.textContent)).toEqual([
    '4.0 GiB',
    '3.0 GiB',
    '3.0 GiB',
    '0 B',
  ]);
  expect(
    screen.getByText('Insufficient memory for another deployment.')
  ).toBeVisible();
  expect(save).toBeDisabled();

  await user.clear(build.getByRole('spinbutton'));
  expect(
    screen.getByRole('columnheader', { name: 'Draft preview' })
  ).toBeVisible();
  expect(build.getAllByRole('cell').map((cell) => cell.textContent)).toEqual([
    '45',
    '',
    '45',
    '45',
  ]);
  await user.click(save);
  expect(await screen.findByText('Revision 8')).toBeVisible();
  expect(writes).toEqual([
    { revision: 7, policy: { ...mockStatus.policy, overrides: {} } },
  ]);
});

test('only allows tighter host limits and a longer deployment cooldown on the same revision', async () => {
  const { user, writes, save } = await setup({ effective });
  const cpu = screen.getByLabelText('Host override · CPU per container (%)');
  const cooldown = screen.getByLabelText(
    'Host override · Deployment cooldown (s)'
  );
  const deployments = screen.getByLabelText(
    'Host override · Concurrent deployments'
  );
  fireEvent.change(cpu, { target: { value: '16' } });
  fireEvent.change(cooldown, { target: { value: '59' } });
  fireEvent.change(deployments, { target: { value: '1.5' } });
  expect(cpu).toBeInvalid();
  expect(cooldown).toBeInvalid();
  expect(deployments).toBeInvalid();
  expect(save).toBeDisabled();
  await user.click(screen.getByRole('radio', { name: 'Inherit' }));
  expect(
    screen.queryByLabelText('Host override · Concurrent deployments')
  ).toBeNull();
  expect(save).toBeDisabled();
  await user.click(screen.getByRole('radio', { name: 'Observe Only' }));
  fireEvent.change(
    screen.getByLabelText('Host override · CPU per container (%)'),
    { target: { value: '0' } }
  );
  fireEvent.change(
    screen.getByLabelText('Host override · Deployment cooldown (s)'),
    { target: { value: '120' } }
  );
  fireEvent.change(
    screen.getByLabelText('Host override · Concurrent deployments'),
    { target: { value: '1' } }
  );
  expect(writes).toEqual([]);
  await user.click(save);
  expect(await screen.findByText('Revision 8')).toBeVisible();
  expect(writes).toEqual([
    {
      revision: 7,
      policy: {
        ...mockStatus.policy,
        overrides: {
          maxConcurrentDeployments: 1,
          deploymentCooldownSeconds: 120,
        },
      },
    },
  ]);
});

test('reports stale capacity and a superseded override without blocking unrelated edits', async () => {
  const { user, writes, save } = await setup({
    effective: {
      ...effective,
      warnings: ['The global build CPU limit takes precedence.'],
      capacity: {
        cpuCores: 4,
        memoryMiB: 4096,
        fresh: false,
        reason: 'Host data is unavailable.',
      },
    },
    policy: { ...mockStatus.policy, overrides: { buildCPUPercent: 50 } },
  });
  expect(
    screen.getByText('The global build CPU limit takes precedence.')
  ).toBeVisible();
  expect(screen.getByText('Waiting for fresh data')).toBeVisible();
  expect(screen.getByText('Host data is unavailable.')).toBeVisible();
  const capacity = within(screen.getByRole('table', { name: 'Host capacity' }));
  expect(capacity.getAllByText('—')).toHaveLength(6);
  fireEvent.change(screen.getByLabelText('Host override · Build memory (%)'), {
    target: { value: '55' },
  });
  await user.click(save);
  expect(await screen.findByText('Revision 8')).toBeVisible();
  expect(writes).toEqual([
    {
      revision: 7,
      policy: {
        ...mockStatus.policy,
        overrides: { buildCPUPercent: 50, buildMemoryPercent: 55 },
      },
    },
  ]);
});

test('keeps host overrides in the draft if global limits become unavailable', async () => {
  const { user, save, writes } = await setup({ effective });
  const input = 'Host override · Concurrent builds';
  fireEvent.change(screen.getByLabelText(input), { target: { value: '1' } });
  server.use(http.get(url, () => HttpResponse.json(mockStatus)));
  await user.click(screen.getByText('Refresh host fixture'));
  expect(await screen.findByText(/Host overrides are hidden/)).toBeVisible();
  expect(save).toBeDisabled();
  expect(screen.queryByText(/Preview for Static and Hybrid/)).toBeNull();
  server.use(
    http.get(url, () => HttpResponse.json({ ...mockStatus, effective }))
  );
  await user.click(screen.getByText('Refresh host fixture'));
  expect(await screen.findByLabelText(input)).toHaveValue(1);
  expect(save).toBeEnabled();
  expect(writes).toEqual([]);
});

test.each([200, 502])(
  'refreshes the latest mode and shows partial rollback after HTTP %i',
  async (code) => {
    const { user } = await setup({
      policy: { ...mockStatus.policy, mode: 'hybrid' },
      canRollback: true,
    });
    const updated = {
      ...mockStatus,
      revision: 8,
      canRollback: true,
      message: 'One workload is still waiting.',
    };
    let reads = 0;
    server.use(
      http.post(`${url}/rollback`, () =>
        HttpResponse.json(code === 200 ? updated : { message: 'Failed' }, {
          status: code,
        })
      ),
      http.get(url, () => {
        reads += 1;
        return HttpResponse.json(updated);
      })
    );
    vi.mocked(confirm).mockResolvedValueOnce(true);
    const log = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      await user.click(screen.getByText('Roll back adjustments'));
      expect(await screen.findByText('Revision 8')).toBeVisible();
      expect(
        await screen.findByText(
          code === 200 ? /Rollback incomplete/ : /Rollback was not confirmed/
        )
      ).toBeVisible();
      expect(screen.getByRole('radio', { name: 'Observe Only' })).toBeChecked();
      expect(screen.getByText('One workload is still waiting.')).toBeVisible();
      expect(reads).toBe(1);
      expect(screen.getByText('Roll back adjustments')).toBeEnabled();

      const failure = expect.objectContaining({
        response: expect.objectContaining({ status: 502 }),
      });
      expect(log.mock.calls).toEqual(code === 502 ? [[failure]] : []);
    } finally {
      log.mockRestore();
    }
  }
);

test('names only adopted containers still waiting for a finite CPU limit', async () => {
  const limits = {
    nanoCPUs: 0,
    cpuPeriod: 100000,
    cpuQuota: -1,
    cpuShares: 512,
    memory: 268435456,
    memoryReservation: 0,
    memorySwap: 268435456,
  };
  const row = {
    id: '123',
    name: 'worker-1',
    stack: 'store',
    service: 'worker',
    priority: 'low',
    managed: false,
    adopted: true,
    originalCPU: 0,
    protectedCPU: 800000000,
    current: limits,
    proposed: { ...limits, cpuQuota: 80000 },
    reason: 'Waiting for confirmation',
  };
  const { writes } = await setup({
    workloads: [
      row,
      { ...row, id: '124', name: 'unmanaged', adopted: false },
      { ...row, id: '125', name: 'bounded', current: row.proposed },
    ],
  });
  const notice = screen
    .getByText('Adopted containers with unlimited CPU')
    .closest('p');
  expect(notice).toHaveTextContent('worker-1');
  expect(notice).not.toHaveTextContent('unmanaged');
  expect(notice).not.toHaveTextContent('bounded');
  expect(writes).toEqual([]);
});

test('warns about unresolved Recreate outcomes without sending an update', async () => {
  const { writes } = await setup({
    message: 'Recreate recovery pending for worker. Check both container IDs.',
  });
  const warning = screen.getByText(/Recreate recovery pending/);
  expect(warning).toHaveAttribute('role', 'alert');
  expect(warning).toHaveTextContent('Keep only one running');
  expect(writes).toEqual([]);
});

test('shows recovery scope and immutable container links from structured records without relying on message text', async () => {
  const { writes, user } = await setup({
    policy: { ...mockStatus.policy, mode: 'hybrid' },
    message: 'Automatic adjustments are paused.',
    recoveries: [
      {
        name: 'db-1',
        originalId: '0123456789abcdef',
        replacementId: 'fedcba9876543210',
        reason: 'Previous state unknown',
        blocksAdmissions: true,
      },
      {
        name: 'worker',
        originalId: '1234567890123456',
        reason: 'Waiting for network confirmation',
        blocksAdmissions: false,
      },
    ],
  });
  const notice = screen.getByRole('region', { name: 'Recreate recovery' });
  expect(notice).toHaveTextContent('Host-wide · New allocations paused');
  expect(notice).toHaveTextContent('This workload only');
  expect(notice).toHaveTextContent(
    'Pausing new allocations does not stop running services.'
  );
  expect(notice).toHaveTextContent('wait for a fresh host sample');
  expect(notice).not.toHaveTextContent('Stop unconfirmed.');
  expect(notice).not.toHaveTextContent('Access and webhook transfer pending.');
  expect(notice).toHaveTextContent('Previous state unknown');
  expect(notice).toHaveTextContent('Waiting for network confirmation');
  expect(screen.getByText('Original · 0123456789ab')).toHaveAttribute(
    'title',
    '0123456789abcdef'
  );
  expect(screen.getByText('Replacement · fedcba987654')).toHaveAttribute(
    'title',
    'fedcba9876543210'
  );
  expect(screen.getAllByText(/^Replacement ·/)).toHaveLength(1);
  await user.click(screen.getByText('Collapse'));
  expect(screen.getByText('Pending recoveries · 2')).toBeVisible();
  expect(writes).toEqual([]);
});

test('does not infer a recovery warning from old message text when records are explicitly empty', async () => {
  await setup({
    message: 'Recreate recovery pending was previously reported.',
    recoveries: [],
  });
  expect(screen.getByText(/Recreate recovery pending/)).toHaveAttribute(
    'role',
    'status'
  );
  expect(screen.queryByText(/Keep only one running/)).toBeNull();
});

test('explains unconfirmed stops and delayed transfers on the affected workloads without making changes', async () => {
  const { writes } = await setup({
    recoveries: [
      {
        name: 'worker',
        originalId: '1111',
        reason: 'Checking original process',
        blocksAdmissions: false,
        stopPending: true,
      },
      {
        name: 'queue',
        originalId: '2222',
        replacementId: '3333',
        reason: 'Waiting for verification',
        blocksAdmissions: false,
        handoffPending: true,
      },
    ],
  });

  const [worker, queue] = screen.getAllByRole('listitem');
  expect(worker).toHaveTextContent('worker');
  expect(worker).toHaveTextContent('Stop unconfirmed.');
  expect(worker).toHaveTextContent(/process start time/);
  expect(worker).not.toHaveTextContent('Access and webhook transfer pending.');
  expect(queue).toHaveTextContent('queue');
  expect(queue).toHaveTextContent('Access and webhook transfer pending.');
  expect(queue).toHaveTextContent(/replacement is healthy/);
  expect(queue).not.toHaveTextContent('Stop unconfirmed.');
  expect(screen.queryByText(/Pausing new allocations/)).toBeNull();
  expect(screen.queryByText(/wait for a fresh host sample/)).toBeNull();
  expect(writes).toEqual([]);
});

async function submitRollback(rollbackPending: boolean) {
  const { user } = await setup({
    policy: { ...mockStatus.policy, mode: 'hybrid' },
    canRollback: true,
  });
  const updated = {
    ...mockStatus,
    revision: 8,
    rollbackPending,
    canRollback: rollbackPending,
    recoveries: [],
  };
  server.use(
    http.post(`${url}/rollback`, () => HttpResponse.json(updated)),
    http.get(url, () => HttpResponse.json(updated))
  );
  vi.mocked(confirm).mockResolvedValueOnce(true);
  await user.click(screen.getByText('Roll back adjustments'));
  expect(await screen.findByText('Revision 8')).toBeVisible();
  return user;
}

test('shows a partial rollback after HTTP success and keeps remaining work visible when collapsed', async () => {
  const user = await submitRollback(true);
  expect(await screen.findByText('Rollback incomplete.')).toBeVisible();
  expect(screen.getByText(/Other workloads may already/)).toBeVisible();
  expect(screen.queryByText(/Rollback complete/)).toBeNull();
  await user.click(screen.getByText('Collapse'));
  expect(screen.getByText('Rollback pending')).toBeVisible();
});

test('shows a completed rollback when the server confirms no pending work', async () => {
  await submitRollback(false);
  expect(
    await screen.findByText('Rollback complete · Observe Only')
  ).toBeVisible();
  expect(screen.queryByText(/Rollback incomplete/)).toBeNull();
  expect(screen.queryByText('Roll back adjustments')).toBeNull();
});

function memoryScenario(): Partial<Status> {
  const inventory = [
    'portainer-agent',
    'vector',
    'api-1',
    'api-2',
    'worker',
  ].map((name) => ({
    id: name + '-id',
    name,
    stack: 'store',
    service: name.startsWith('api') ? 'api' : name,
    state: 'running',
    protected: name === 'portainer-agent',
    reason: '',
    collector: name === 'vector',
    healthy: true,
  }));
  return {
    memoryProtection: {
      sync: 'applied',
      appliedRevision: 7,
      message: '',
      incident: false,
      nextId: 'worker-id',
      inventory,
      inventoryToken: 'reviewed-inventory',
      quarantines: [],
    },
    policy: {
      ...mockStatus.policy,
      memoryProtection: {
        ...defaultProtection(),
        keepOrder: [
          {
            tier: 'lastResort',
            minRunning: 0,
            target: { scope: 'container', value: 'vector' },
          },
          {
            tier: 'priority',
            minRunning: 1,
            target: { scope: 'service', value: 'store/api' },
          },
          {
            tier: 'priority',
            minRunning: 0,
            target: { scope: 'container', value: 'worker' },
          },
        ],
      },
    },
  };
}

test('configures memory protection in preview mode with explicit stop rules and ordered thresholds', async () => {
  const { user, save, writes } = await setup();
  await user.click(screen.getByText('Configure memory protection'));
  expect(
    screen.getByLabelText('Allow automatic stops in Hybrid')
  ).toBeDisabled();
  await user.type(screen.getByLabelText('Workload name'), 'vector');
  await user.click(screen.getByText('Add to keep order'));
  const tier = screen.getByRole('combobox', { name: 'Protection for vector' });
  expect(tier).toHaveValue('locked');
  expect(screen.getByLabelText('Min running for vector')).toBeDisabled();
  await user.selectOptions(tier, 'lastResort');
  const recovery = screen.getByLabelText('Recover above (MiB)');
  fireEvent.change(recovery, { target: { value: '4096' } });
  expect(save).toBeDisabled();
  expect(screen.getByText(/Use increasing positive/)).toBeVisible();
  fireEvent.change(recovery, { target: { value: '5120' } });
  await user.click(save);
  await waitFor(() =>
    expect(writes).toEqual([
      {
        revision: 7,
        policy: {
          ...mockStatus.policy,
          memoryProtection: {
            ...defaultProtection(),
            keepOrder: [
              {
                tier: 'lastResort',
                minRunning: 0,
                target: { scope: 'container', value: 'vector' },
              },
            ],
          },
        },
      },
    ])
  );
});

test('uses the full inventory for ordered simulation, preserves the service floor and keeps the Agent independent of Vector', async () => {
  const { user, writes } = await setup(memoryScenario());
  expect(screen.getByText(/Server candidate · worker/)).toBeVisible();
  expect(screen.getByText('Next to stop · worker')).toBeVisible();
  expect(screen.getByLabelText('Move store/api up')).toBeDisabled();
  await user.click(screen.getByLabelText('Move worker up'));
  expect(screen.getByText('Next to stop · api-1')).toBeVisible();
  await user.click(screen.getByText('Simulate one stop'));
  await user.click(screen.getByText('Confirm new sample'));
  expect(screen.getByText('Next to stop · worker')).toBeVisible();
  await user.click(screen.getByText('Simulate one stop'));
  await user.click(screen.getByText('Confirm new sample'));
  expect(
    screen.getByText('No eligible replica at this threshold.')
  ).toBeVisible();
  fireEvent.change(screen.getByRole('slider'), { target: { value: '900' } });
  expect(screen.getByText('Next to stop · vector')).toBeVisible();
  await user.click(screen.getByLabelText('Simulate Vector outage'));
  expect(
    screen.getByText('Vector offline · Agent still connected')
  ).toBeVisible();
  expect(screen.getByText('Simulate one stop')).toBeDisabled();
  await user.click(screen.getByLabelText('Simulate Agent disconnect'));
  expect(screen.getByText(/Actions paused/)).toBeVisible();
  await user.click(screen.getByText('Reset simulation'));
  expect(screen.getByText('Simulated stops · 0')).toBeVisible();
  expect(writes).toEqual([]);
});

test('requires a current acknowledged revision, Hybrid and explicit confirmation before enabling stops', async () => {
  const { user, save, writes } = await setup(memoryScenario());
  const checkbox = screen.getByLabelText('Allow automatic stops in Hybrid');
  expect(checkbox).toBeDisabled();
  await user.click(screen.getByRole('radio', { name: 'Hybrid' }));
  expect(checkbox).not.toBeChecked();
  await user.click(checkbox);
  await user.click(screen.getByRole('radio', { name: 'Observe Only' }));
  expect(checkbox).not.toBeChecked();
  await user.click(screen.getByRole('radio', { name: 'Hybrid' }));
  await user.click(checkbox);
  expect(screen.getByText(/Automatic stops interrupt services/)).toBeVisible();
  vi.mocked(confirm).mockResolvedValueOnce(false).mockResolvedValueOnce(true);
  await user.click(save);
  expect(writes).toEqual([]);
  await user.click(save);
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({
    revision: 7,
    memoryInventoryToken: 'reviewed-inventory',
    policy: { mode: 'hybrid', memoryProtection: { mode: 'enforce' } },
  });
  expect(await screen.findByText('Memory protection · pending')).toBeVisible();
});

test.each(['pending', 'disconnected', 'rejected', 'applied'])(
  'blocks arming while the latest revision lacks an acknowledgment (%s)',
  async (sync) => {
    const data = memoryScenario();
    const { user, writes } = await setup({
      ...data,
      memoryProtection: { ...data.memoryProtection!, sync, appliedRevision: 6 },
    });
    await user.click(screen.getByRole('radio', { name: 'Hybrid' }));
    expect(
      screen.getByLabelText('Allow automatic stops in Hybrid')
    ).toBeDisabled();
    expect(writes).toEqual([]);
  }
);

test('requires confirmation and sends only the server revision and Docker ID to release a quarantine', async () => {
  const data = memoryScenario();
  const quarantine = {
    id: 'worker-id',
    name: 'worker',
    phase: 'stopped',
    at: mockStatus.sample.at,
    restartPolicy: 'always',
    reason: 'Host memory pressure',
  };
  const { user, writes } = await setup({
    ...data,
    memoryProtection: { ...data.memoryProtection!, quarantines: [quarantine] },
  });
  vi.mocked(confirm).mockResolvedValueOnce(false).mockResolvedValueOnce(true);
  await user.click(screen.getByText('Release worker'));
  expect(writes).toEqual([]);
  await user.click(screen.getByText('Release worker'));
  expect(await screen.findByText(/Workload released/)).toBeVisible();
  expect(writes).toEqual([{ revision: 7, releaseId: 'worker-id' }]);
  expect(screen.queryByText('Release worker')).toBeNull();
});

test('blocks an unconfirmed quarantine release until automatic stops are disabled on the saved policy', async () => {
  const scenario = memoryScenario();
  const { user, writes } = await setup({
    policy: {
      ...scenario.policy!,
      mode: 'hybrid',
      memoryProtection: {
        ...scenario.policy!.memoryProtection!,
        mode: 'enforce',
      },
    },
    memoryProtection: {
      ...scenario.memoryProtection!,
      quarantines: [
        {
          id: 'worker-id',
          name: 'worker',
          phase: 'uncertain',
          at: mockStatus.sample.at,
          restartPolicy: 'always',
          reason: 'No response',
        },
      ],
    },
  });
  expect(screen.getByText('Release worker')).toBeDisabled();
  await user.click(screen.getByLabelText('Allow automatic stops in Hybrid'));
  expect(screen.getByText('Release worker')).toBeDisabled();
  expect(writes).toEqual([]);
});

test('does not let an armed rule cover the active Agent or a collector by project name', async () => {
  const { user, writes, save } = await setup(memoryScenario());
  await user.click(screen.getByRole('radio', { name: 'Hybrid' }));
  await user.click(screen.getByLabelText('Allow automatic stops in Hybrid'));
  await user.selectOptions(screen.getByLabelText('Target type'), 'stack');
  await user.type(screen.getByLabelText('Workload name'), 'store');
  await user.click(screen.getByText('Add to keep order'));
  await user.selectOptions(
    screen.getByLabelText('Protection for store'),
    'standard'
  );
  expect(screen.getByText(/Lock or exclude portainer-agent/)).toBeVisible();
  expect(save).toBeDisabled();
  expect(writes).toEqual([]);
});

test('rebinding requires explicit consent and sends only the token for the reviewed inventory', async () => {
  const data = memoryScenario();
  const memoryProtection = {
    ...data.memoryProtection!,
    inventoryToken: 'updated-inventory',
    inventory: [
      ...data.memoryProtection!.inventory,
      {
        ...data.memoryProtection!.inventory[1],
        name: 'other',
        id: 'zzz',
        state: 'exited',
      },
    ],
  };
  const policy = {
    ...data.policy!,
    mode: 'hybrid' as const,
    memoryProtection: {
      ...data.policy!.memoryProtection!,
      mode: 'enforce' as const,
    },
  };
  const { user, save, writes } = await setup({ memoryProtection, policy });
  expect(save).toBeDisabled();
  vi.mocked(confirm).mockResolvedValueOnce(false).mockResolvedValueOnce(true);
  await user.click(screen.getByText('Review and rebind targets'));
  expect(writes).toEqual([]);
  await user.click(screen.getByText('Review and rebind targets'));
  await waitFor(() =>
    expect(writes).toEqual([
      {
        revision: 7,
        policy,
        memoryInventoryToken: 'updated-inventory',
      },
    ])
  );
});

test.each([undefined, '', '   '])(
  'requires a valid inventory token to enable stops (%s)',
  async (inventoryToken) => {
    const data = memoryScenario();
    const { user, writes } = await setup({
      ...data,
      memoryProtection: { ...data.memoryProtection!, inventoryToken },
    });
    await user.click(screen.getByRole('radio', { name: 'Hybrid' }));
    expect(
      screen.getByLabelText('Allow automatic stops in Hybrid')
    ).toBeDisabled();
    expect(writes).toEqual([]);
  }
);

test.each(['id', 'token'])(
  'rejects confirmation if the inventory %s changes while the dialog is open',
  async (change) => {
    const data = memoryScenario();
    const { user, save, writes } = await setup(data);
    await user.click(screen.getByRole('radio', { name: 'Hybrid' }));
    await user.click(screen.getByLabelText('Allow automatic stops in Hybrid'));
    let finishConfirm!: (answer: boolean) => void;
    const response = new Promise<boolean>((resolve) => {
      finishConfirm = resolve;
    });
    vi.mocked(confirm).mockReturnValueOnce(response);
    await user.click(save);
    const memoryProtection = {
      ...data.memoryProtection!,
      message: 'Host inventory refreshed',
      inventoryToken:
        change === 'token'
          ? 'renewed-token'
          : data.memoryProtection!.inventoryToken,
      inventory: data.memoryProtection!.inventory.map((item) =>
        change === 'id' && item.name === 'worker'
          ? { ...item, id: 'new-worker-id' }
          : item
      ),
    };
    server.use(
      http.get(url, () =>
        HttpResponse.json({ ...mockStatus, ...data, memoryProtection })
      )
    );
    await user.click(screen.getByText('Refresh host fixture'));
    await screen.findByText('Host inventory refreshed');
    await act(async () => {
      finishConfirm(true);
      await response;
    });
    expect(
      await screen.findByText(/Host inventory or policy status changed/)
    ).toBeVisible();
    expect(writes).toEqual([]);
  }
);

test('shows the actual protected Agent under an explicit Always keep rule and keeps its protection locked', async () => {
  const { user, writes } = await setup(memoryScenario());
  await user.type(screen.getByLabelText('Workload name'), 'portainer-agent');
  await user.click(screen.getByText('Add to keep order'));
  const tier = screen.getByLabelText('Protection for portainer-agent');
  expect(tier).toHaveValue('locked');
  expect(tier).toBeDisabled();
  expect(screen.getByText('1 locked by Portainer')).toBeVisible();
  expect(screen.queryByText('No current matches')).toBeNull();
  const row = screen.getByText(
    /portainer-agent · running · portainer-ag · Always keep/
  );
  const summary = row.closest('details')!.querySelector('summary')!;
  expect(summary).toHaveTextContent('1 running · 1 matched');
  await user.click(summary);
  expect(row).toHaveTextContent(
    'portainer-agent · running · portainer-ag · Always keep'
  );
  expect(screen.getByText('Next to stop · worker')).toBeVisible();
  expect(writes).toEqual([]);
});
