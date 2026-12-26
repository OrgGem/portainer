import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';
import { vi } from 'vitest';

import { createMockUser } from '@/react-tools/test-mocks';
import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';

import { GlobalMonitoring, EnvironmentMonitoring } from './Monitoring';
import { Workload, top } from './workloads';
import { mockStatus } from './ResourcePolicy/mockStatus';

vi.mock('@/react/hooks/useCurrentEnvironment', () => ({
  useCurrentEnvironment: () => ({
    data: { Id: 1, Type: 1, Name: 'Orders', Status: 1 },
  }),
}));
vi.mock('@/react/portainer/environments/environment-groups/queries', () => ({
  useGroups: () => ({ data: [{ Id: 2, Name: 'West' }] }),
}));

function item(id: string, project: string, cpu: number): Workload {
  return {
    id,
    name: id,
    project,
    service: 'db',
    state: 'running',
    usage: {
      at: new Date().toISOString(),
      cpu,
      memory: 50,
      rx: null,
      tx: null,
      read: null,
      write: null,
    },
  };
}
function sample() {
  return {
    cpu: { used: 1, total: 4, unit: 'cores' },
    memory: { used: 500, total: 2000, unit: 'bytes' },
    mounts: [
      {
        target: '/data',
        type: 'ext4',
        data: { used: 75, total: 100, unit: 'bytes' },
      },
    ],
    notes: [],
    sampledAt: new Date().toISOString(),
    source: 'Linux host',
  };
}

test('ranks complete services by project and drops missing samples instead of counting zero', () => {
  const rows = [
    item('a', 'one', 2),
    item('b', 'one', 1),
    item('c', 'two', 2.5),
  ];
  expect(top(rows, 'cpu', true).map((g) => g.value)).toEqual([3, 2.5]);
  rows[1].usage = null;
  expect(top(rows, 'cpu', true).map((g) => g.name)).toEqual(['two / db']);
  expect(top(rows, 'rx', false)).toEqual([]);
  expect(top(rows, 'cpu', false).map((g) => g.name)).toEqual(['c', 'a']);
});

test('global page samples visible Docker hosts only, filters groups and never requests workloads', async () => {
  const paths: string[] = [];
  server.use(
    http.get('/api/endpoints', () =>
      HttpResponse.json(
        Array.from({ length: 12 }, (_, i) => ({
          Id: i + 1,
          Type: 1,
          Name: `Host ${i + 1}`,
          Status: i === 0 ? 2 : 1,
          GroupId: i === 11 ? 2 : 1,
        }))
      )
    ),
    http.get('/api/endpoints/:id/metrics', ({ params }) => {
      paths.push(String(params.id));
      return HttpResponse.json(sample());
    })
  );
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(GlobalMonitoring))
  );
  render(<View />);
  await waitFor(() => expect(paths).toHaveLength(9));
  expect(paths).not.toContain('1');
  expect(
    screen.getByText('Offline', { selector: 'span[data-ok]' })
  ).toBeVisible();
  const user = userEvent.setup();
  await user.selectOptions(screen.getByLabelText('Environment group'), '2');
  await waitFor(() => expect(paths).toContain('12'));
  expect(screen.queryByText('Host 2')).not.toBeInTheDocument();
  expect(screen.getByText('Host 12')).toBeVisible();
});

test('overview, rankings and storage use one host sample and one authorized batch', async () => {
  let hosts = 0;
  let workloads = 0;
  let policies = 0;
  server.use(
    http.get('/api/endpoints/1/metrics', () => {
      hosts += 1;
      return HttpResponse.json(sample());
    }),
    http.get('/api/endpoints/1/monitoring/metrics', () => {
      workloads += 1;
      return HttpResponse.json({
        sampledAt: new Date().toISOString(),
        containers: [item('db-1', 'orders', 2), item('db-2', 'orders', 1)],
      });
    }),
    http.get('/api/endpoints/1/resource-policy', () => {
      policies += 1;
      return HttpResponse.json(mockStatus);
    }),
    http.get('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json({ ContainerID: 'test', SyncState: 'Synced' })
    )
  );
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(EnvironmentMonitoring))
  );
  render(<View />);
  const user = userEvent.setup();
  expect(await screen.findByText('orders / db')).toBeVisible();
  expect(screen.getByText('3.000')).toBeVisible();
  await user.click(screen.getByText('Containers'));
  expect(screen.getByText('db-2')).toBeVisible();
  await user.click(screen.getByText('Storage'));
  expect(await screen.findByText('Managed Vector')).toBeVisible();
  expect(screen.getByText('/data')).toBeVisible();
  await user.click(screen.getByText('Overview'));
  expect(screen.getByText('Refresh now')).toBeDisabled();
  expect(hosts).toBe(1);
  expect(workloads).toBe(1);
  expect(policies).toBe(1);
  expect(screen.getByText('Resource management')).toBeVisible();
});

test('regular users cannot see or fetch the resource policy', async () => {
  let requests = 0;
  server.use(
    http.get('/api/endpoints/1/metrics', () => HttpResponse.json(sample())),
    http.get('/api/endpoints/1/monitoring/metrics', () =>
      HttpResponse.json({
        sampledAt: new Date().toISOString(),
        containers: [item('db', 'orders', 1)],
      })
    ),
    http.get('/api/endpoints/1/resource-policy', () => {
      requests += 1;
      return HttpResponse.json(mockStatus);
    })
  );
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(EnvironmentMonitoring)),
    createMockUser({ Role: 2 })
  );
  render(<View />);
  expect(await screen.findByText('1.000')).toBeVisible();
  expect(screen.queryByText('Resource management')).not.toBeInTheDocument();
  expect(requests).toBe(0);
});
