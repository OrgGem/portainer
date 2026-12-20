import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, vi } from 'vitest';

import axios from '@/portainer/services/axios/axios';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';

import type { TopologyNode } from './topology';
import { TopologyMonitoring } from './TopologyMonitoring';

const web: TopologyNode = {
  kind: 'container',
  id: 'web',
  name: 'web',
  key: '3/container/web',
  host: { Id: 3, Name: 'West', Type: 2 },
  nodeName: 'worker-1',
  address: '',
  details: [],
  summary: '',
  running: true,
};
const service = {
  ...web,
  members: [
    web,
    { ...web, key: '3/container/second', id: 'second' },
    { ...web, id: 'old', running: false },
  ],
};

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

function mount(
  node: TopologyNode,
  containers: unknown[] = [],
  accounting = true
) {
  vi.useFakeTimers();
  const sampledAt = new Date().toISOString();
  const host = {
    sampledAt,
    cpu: { used: 1, total: 2, unit: 'cores' },
    memory: { used: 1024, total: 4096, unit: 'bytes' },
    mounts: [{ data: { used: 512, total: 4096, unit: 'bytes' } }],
    source: 'Linux host',
  };
  const get = vi.spyOn(axios, 'get').mockImplementation(
    async (url) =>
      ({
        data: url.includes('/monitoring/')
          ? { sampledAt, containers, accounting }
          : host,
      }) as Awaited<ReturnType<typeof axios.get>>
  );
  const View = withTestQueryProvider(
    withTestRouter(TopologyMonitoring, {
      stateConfig: [
        { name: 'docker', url: '/' },
        { name: 'docker.monitoring', url: ':endpointId/monitoring' },
      ],
      route: 'docker',
    })
  );
  render(<View node={node} />);
  return get;
}

function toggle() {
  fireEvent.click(screen.getByRole('button', { name: 'Monitoring' }));
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

function row(id: string, age = 0) {
  return {
    id,
    name: 'web',
    state: 'running',
    usage: {
      at: new Date(Date.now() - age).toISOString(),
      cpu: 0.75,
      memory: 512,
      rx: 1024,
      tx: null,
    },
  };
}

test('loads only on demand and shares a single targeted batch across running replicas', async () => {
  const get = mount(service, [
    row('web'),
    row('second'),
    row('old'),
    row('unrelated'),
  ]);
  await advance(35000);
  expect(get).not.toHaveBeenCalled();
  toggle();
  await advance(10);
  expect(get.mock.calls.map(([url]) => url).sort()).toEqual([
    '/endpoints/3/metrics',
    '/endpoints/3/monitoring/metrics?view=workloads',
  ]);
  get.mock.calls.forEach(([, options]) =>
    expect(options?.headers).toHaveProperty(
      'X-PortainerAgent-Target',
      'worker-1'
    )
  );
  expect(screen.getByText('1.00 cores · 50.0%')).toBeVisible();
  expect(screen.getByText('512 B · 12.5%')).toBeVisible();
  expect(screen.getByText('1.500 cores')).toBeVisible();
  expect(screen.getByText('1.0 KiB')).toBeVisible();
  expect(screen.getByText('2.0 KiB/s')).toBeVisible();
  expect(screen.getByText('Unavailable')).toBeVisible();
  expect(screen.getByRole('link', { name: 'Open monitoring' })).toHaveAttribute(
    'href',
    expect.stringContaining('/3/monitoring')
  );
  toggle();
  await advance(60000);
  expect(get).toHaveBeenCalledTimes(2);
});

test('a stopped local container only asks for host usage', async () => {
  const get = mount({
    ...web,
    running: false,
    host: { Id: 1, Name: 'Local', Type: 1 },
    nodeName: undefined,
  });
  toggle();
  await advance(10);
  expect(get).toHaveBeenCalledTimes(1);
  expect(get.mock.calls[0][0]).toBe('/endpoints/1/metrics');
  expect(get.mock.calls[0][1]?.headers).toEqual({});
  expect(screen.getByText('No running containers.')).toBeVisible();
});

test('shows old Agent capacity as unknown usage and marks old readings stale', async () => {
  const get = mount({ ...web, kind: 'network' });
  get.mockResolvedValueOnce({
    data: {
      sampledAt: new Date(Date.now() - 80000).toISOString(),
      cpu: { used: null, total: 8 },
      memory: { used: null, total: 4096 },
      mounts: [],
      notes: ['Agent host metrics unavailable.'],
    },
  });
  toggle();
  await advance(10);
  expect(get).toHaveBeenCalledTimes(1);
  expect(screen.getAllByText('Unavailable')).toHaveLength(3);
  expect(screen.getByText(/Stale/)).toBeVisible();
  expect(screen.getByText('Agent host metrics unavailable.')).toBeVisible();
});

test('does not substitute another same-named container for a missing replica', async () => {
  mount(service, [row('web'), row('web'), row('replacement')]);
  toggle();
  await advance(10);
  expect(screen.getByText('Incomplete sample · 1 of 2 measured')).toBeVisible();
  expect(screen.queryByText(/1.500 cores|KiB\/s/)).toBeNull();
});

test('keeps network rates when Docker cgroup accounting is disabled', async () => {
  mount(web, [row('web')], false);
  toggle();
  await advance(10);
  expect(screen.getByText('1.0 KiB/s')).toBeVisible();
  expect(screen.queryByText('0.750 cores')).toBeNull();
  expect(screen.getByText(/cgroup accounting is disabled/)).toBeVisible();
});

test('discards cached readings after access is revoked on the next sample', async () => {
  const get = mount(web, [row('web')]);
  toggle();
  await advance(10);
  expect(screen.getByText('0.750 cores')).toBeVisible();
  const denied = { response: { status: 403 } };
  const logged = vi.spyOn(console, 'error').mockImplementation(() => {});
  get.mockRejectedValue(denied);
  await advance(29989);
  expect(get).toHaveBeenCalledTimes(2);
  await advance(20);
  expect(get).toHaveBeenCalledTimes(4);
  expect(logged.mock.calls).toEqual([[denied], [denied]]);
  expect(screen.getAllByText('Access denied')).toHaveLength(2);
  expect(screen.queryByText('0.750 cores')).toBeNull();
  expect(screen.queryByText('Linux host')).toBeNull();
});
