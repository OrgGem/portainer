import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';

import type { Observed, ObservedRoute } from './observed';
import type { Traffic } from './trafficProjection';
import { ObservedTraffic } from './ObservedTraffic';

const host = { Id: 1, Name: 'Local', Type: 1 };
const route: Traffic['Routes'][number] = {
  ID: 'be_shop',
  Kind: 'compose',
  Host: 'shop.example',
  Path: '/api',
  Address: '127.0.0.1',
  Port: 8080,
  HTTPSPort: 0,
  Redirect: false,
  Maintenance: false,
  Targets: [],
};
const traffic: Traffic = {
  Installed: true,
  ContainerID: 'gateway',
  Revision: 4,
  Status: 'Synced',
  Created: 1000,
  NetworkMode: 'bridge',
  Routes: [route],
};
const data: ObservedRoute = {
  ID: route.ID,
  Enabled: true,
  TCP: false,
  Count: 60,
  Bytes: 3072,
  Http2xx: 50,
  Http3xx: 0,
  Http4xx: 7,
  Http5xx: 3,
  DurationCount: 58,
  AverageMs: 12,
  P95Ms: 81,
  LastSeen: 1218,
  CanaryCount: 3,
};
const observed: Observed = {
  EndpointID: host.Id,
  ContainerID: traffic.ContainerID,
  Revision: 4,
  Window: 300,
  From: 1100,
  SampledAt: 1220,
  Status: 'ok',
  Skipped: 0,
  Truncated: false,
  Routes: [data],
};

function setup(extra: Partial<Observed> = {}) {
  const onSelect = vi.fn();
  render(
    <ObservedTraffic
      reports={[{ host, traffic, observed: { ...observed, ...extra } }]}
      onSelect={onSelect}
    />
  );
  return onSelect;
}

test('shows measured request volume, rate over the effective range, timing coverage and route drill down', async () => {
  const user = userEvent.setup();
  const select = setup();
  expect(screen.getByText(/HAProxy access logs/)).toBeVisible();
  expect(screen.getByText(/120s of 300s/)).toBeVisible();
  expect(screen.getByText('3.0 KiB')).toBeVisible();
  expect(screen.getByText('81 ms')).toBeVisible();
  expect(screen.getByText(/58 timed/)).toBeVisible();
  expect(screen.getByText(/0\.50? req\/s/)).toBeVisible();
  expect(screen.getByText(/3 canary/)).toBeVisible();
  expect(screen.getByText('50')).toBeVisible();
  await user.click(screen.getByRole('button', { name: /shop\.example\/api/ }));
  expect(select).toHaveBeenCalledWith(1, 'be_shop');
});

test.each<Partial<Observed>>([
  { Status: 'unavailable' },
  { Status: 'not_synced' },
  { Status: 'disabled' },
  { Status: 'not_installed' },
  { EndpointID: 2 },
  { Revision: 5 },
  { ContainerID: 'replacement' },
  { From: 1220 },
  { Routes: [{ ...data, ID: 'unmatched' }] },
  { Routes: [data, data] },
  { Routes: [{ ...data, TCP: true }] },
])(
  'hides counters for unavailable, ambiguous or stale evidence %j',
  (extra) => {
    setup(extra);
    expect(screen.queryByText('81 ms')).toBeNull();
    expect(screen.queryByText('3.0 KiB')).toBeNull();
    expect(screen.queryByText(/req\/s/)).toBeNull();
  }
);

test('marks incomplete logs and suppresses extrapolated rates', () => {
  setup({ Status: 'partial', Truncated: true, Skipped: 3 });
  expect(screen.getByText(/Partial/)).toBeVisible();
  expect(screen.getByText(/truncated/i)).toBeVisible();
  expect(screen.getByText(/3 skipped/)).toBeVisible();
  expect(screen.getByText('81 ms')).toBeVisible();
  expect(screen.queryByText(/req\/s/)).toBeNull();
});

test('separates TCP sessions from HTTP requests across hosts with the same route ID', () => {
  const peer = { Id: 2, Name: 'Remote', Type: 2 };
  const proxy = { ...route, Kind: 'tcp_dedicated' as const };
  const sessions = {
    ...data,
    TCP: true,
    CanaryCount: 0,
    Http2xx: 0,
    Http3xx: 0,
    Http4xx: 0,
    Http5xx: 0,
  };
  render(
    <ObservedTraffic
      reports={[
        { host, traffic, observed },
        {
          host: peer,
          traffic: { ...traffic, Routes: [proxy] },
          observed: { ...observed, EndpointID: 2, Routes: [sessions] },
        },
      ]}
      onSelect={vi.fn()}
    />
  );
  const local = within(screen.getByRole('table', { name: /Local/ }));
  const remote = within(screen.getByRole('table', { name: /Remote/ }));
  expect(local.getByText(/req\/s/)).toBeVisible();
  expect(remote.getByText(/sessions\/s/)).toBeVisible();
  expect(remote.queryByText('50')).toBeNull();
  expect(remote.queryByText(/req\/s/)).toBeNull();
});

test('distinguishes no retained entries from access logging disabled', () => {
  const off = { ...route, ID: 'off', Path: '/off' };
  const zero = {
    ...data,
    Count: 0,
    Bytes: 0,
    Http2xx: 0,
    Http4xx: 0,
    Http5xx: 0,
    CanaryCount: 0,
    DurationCount: 0,
    LastSeen: 0,
    AverageMs: 0,
    P95Ms: 0,
  };
  render(
    <ObservedTraffic
      reports={[
        {
          host,
          traffic: { ...traffic, Routes: [route, off] },
          observed: {
            ...observed,
            Routes: [zero, { ...zero, ID: off.ID, Enabled: false }],
          },
        },
      ]}
      onSelect={vi.fn()}
    />
  );
  expect(screen.getByText('Logging off')).toBeVisible();
  expect(screen.getByText(/No matching entries/)).toBeVisible();
  expect(screen.queryByText(/req\/s/)).toBeNull();
});

test('shows the five busiest routes and expands on demand', async () => {
  const user = userEvent.setup();
  const routes = Array.from({ length: 7 }, (_, i) => ({
    ...route,
    ID: 'id' + i,
    Path: '/service-' + i,
  }));
  const rows = routes.map(({ ID }, i) => ({
    ...data,
    ID,
    Count: 60 + i,
    Http2xx: 50 + i,
  }));
  render(
    <ObservedTraffic
      reports={[
        {
          host,
          traffic: { ...traffic, Routes: routes },
          observed: { ...observed, Routes: rows },
        },
      ]}
      onSelect={vi.fn()}
    />
  );
  const table = within(screen.getByRole('table'));
  expect(table.getAllByRole('button')).toHaveLength(5);
  expect(table.getAllByRole('button')[0]).toHaveTextContent(
    'shop.example/service-6'
  );
  expect(table.queryByText('shop.example/service-0')).toBeNull();
  await user.click(screen.getByRole('button', { name: /Show more routes/ }));
  expect(table.getAllByRole('button')).toHaveLength(7);
  await user.click(screen.getByRole('button', { name: 'Show top 5 routes' }));
  expect(table.getAllByRole('button')).toHaveLength(5);
});
