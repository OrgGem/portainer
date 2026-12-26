import { render, screen, waitFor, fireEvent } from '@testing-library/react';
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
import { mockStatus } from './mockStatus';
import { validate } from './policy';
import { Status } from './types';

vi.mock('@@/modals/confirm', () => ({ confirm: vi.fn() }));
vi.mock('@uirouter/react', async (original: () => Promise<object>) => ({
  ...(await original()),
  useCurrentStateAndParams: () => ({ params: { resource: 'stack/store' } }),
}));

const url = '/api/endpoints/1/resource-policy';

function Panel() {
  const source = useResourcePolicy(1, true, 30000);
  return (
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
  );
}

async function setup(status: Partial<Status> = {}) {
  const writes: unknown[] = [];
  const initial = { ...mockStatus, ...status };
  server.use(
    http.get(url, () => HttpResponse.json(initial)),
    http.put(url, async ({ request }) => {
      const change = (await request.json()) as { policy: Status['policy'] };
      writes.push(change);
      return HttpResponse.json({ ...initial, ...change, revision: 8 });
    }),
    http.post(`${url}/rollback`, async ({ request }) => {
      writes.push(await request.json());
      return HttpResponse.json({ ...mockStatus, revision: 8 });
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
        current: limits,
        proposed: { ...limits, cpuQuota: 60000 },
        reason: 'Sustained pressure',
      },
    ],
  });
  vi.mocked(confirm).mockResolvedValueOnce(true);
  await user.click(screen.getByText('Recommendations (1)'));
  expect(screen.getByText(/0.60 cores/)).toBeVisible();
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
