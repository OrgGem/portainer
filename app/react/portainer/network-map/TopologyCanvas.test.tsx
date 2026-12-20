import { fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, vi } from 'vitest';

import { inventory } from './graph';
import { addTraffic, Traffic } from './trafficProjection';
import type { Observed } from './observed';
import { MapPanel } from './MapPanel';

vi.mock('@@/Link', () => ({
  Link: ({ children }: { children: React.ReactNode }) => (
    <span>{children}</span>
  ),
}));

const host = { Id: 1, Name: 'Edge', Type: 1 };
function replica(id: string, service: string, dep = '') {
  return {
    Id: id,
    Names: [`/${id}`],
    Image: 'alpine:3.20',
    State: 'running',
    Labels: {
      'com.docker.compose.project': 'shop',
      'com.docker.compose.service': service,
      'com.docker.compose.depends_on': dep,
    },
    NetworkSettings: {
      Networks: {
        internal: {
          NetworkID: 'net',
          IPAddress: `172.18.0.${id.endsWith('1') ? '2' : '3'}`,
        },
      },
    },
  };
}
const snapshot = inventory(
  host,
  [{ Name: 'internal', Id: 'net', Driver: 'bridge' }],
  [
    replica('app-1', 'app', 'db'),
    replica('app-2', 'app', 'db'),
    replica('data', 'db'),
  ]
);
function setup(initialFocus?: string, userId = 2) {
  const user = userEvent.setup();
  const result = render(
    <MapPanel
      inventories={[snapshot]}
      updated={1}
      userId={userId}
      initialFocus={initialFocus}
    />
  );
  return { ...result, user };
}
function button(name: string) {
  return screen.getByRole('button', { name });
}
afterEach(() => window.localStorage.clear());

test('expands in the page and preserves the selection when Escape restores the panel', async () => {
  const { user } = setup();
  await user.click(button('Edge service app'));
  await user.click(button('Toggle full screen'));
  expect(screen.getByRole('dialog', { name: 'Network map' })).toBeVisible();
  await user.keyboard('{Escape}');
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(button('Edge service app')).toHaveAttribute('aria-pressed', 'true');
});

test('keeps the basic layout preference across reloads and supports undo', async () => {
  const { user, unmount } = setup();
  await user.click(screen.getByText('Auto layout'));
  expect(screen.getByText('Auto layout')).toHaveAttribute(
    'aria-pressed',
    'false'
  );
  unmount();
  setup();
  expect(screen.getByText('Auto layout')).toHaveAttribute(
    'aria-pressed',
    'false'
  );
  await user.click(screen.getByText('Auto layout'));
  expect(screen.getByText('Auto layout')).toHaveAttribute(
    'aria-pressed',
    'true'
  );
  await user.click(button('Undo'));
  expect(screen.getByText('Auto layout')).toHaveAttribute(
    'aria-pressed',
    'false'
  );
});

test('groups a stack, expands it and drills through a service to the selected replica', async () => {
  const { user } = setup();
  expect(button('Stacks')).toHaveAttribute('aria-pressed', 'true');
  await user.click(button('Collapse shop'));
  expect(screen.queryByRole('button', { name: 'Edge service app' })).toBeNull();
  await user.click(button('Expand shop'));
  await user.click(button('Edge service app'));
  const info = within(screen.getByLabelText('Resource details'));
  expect(info.getByText('Replicas (2)')).toBeInTheDocument();
  await user.click(info.getByText('app-2'));
  expect(button('Networks')).toHaveAttribute('aria-pressed', 'true');
  expect(button('Edge container app-2')).toHaveAttribute(
    'aria-pressed',
    'true'
  );
  expect(screen.getByLabelText('Focus scope')).toHaveValue('one');
});

test('opens a container deep link, changes scope, and disables a layer without fetching', async () => {
  const { user } = setup('container/data');
  expect(button('Edge container data')).toHaveAttribute('aria-pressed', 'true');
  await user.selectOptions(screen.getByLabelText('Focus scope'), 'impact');
  expect(button('Edge container app-2')).toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: 'Edge network internal' })
  ).toBeNull();
  await user.click(
    screen.getByRole('checkbox', { name: 'Compose dependency' })
  );
  expect(
    screen.queryByRole('button', { name: 'Edge container app-2' })
  ).toBeNull();
  expect(button('Edge container data')).toBeInTheDocument();
});

test('persists keyboard pins per user and restores a reset through undo', async () => {
  const { user, unmount } = setup();
  fireEvent.keyDown(button('Edge service app'), {
    key: 'ArrowRight',
    altKey: true,
  });
  expect(button('Reset pins')).toBeEnabled();
  await user.click(button('Reset pins'));
  expect(button('Reset pins')).toBeDisabled();
  await user.click(button('Undo'));
  expect(button('Reset pins')).toBeEnabled();
  unmount();
  const second = setup(undefined, 3);
  expect(button('Reset pins')).toBeDisabled();
  second.unmount();
  setup();
  expect(button('Reset pins')).toBeEnabled();
});

test('keeps a dense replicated dependency in the diagram instead of falling back to the list', () => {
  const replicas = Array.from({ length: 25 }, (_, i) => [
    replica(`api-${i}`, 'api', 'data'),
    replica(`data-${i}`, 'data'),
  ]).flat();
  render(
    <MapPanel
      userId={1}
      updated={1}
      inventories={[
        inventory(host, [{ Id: 'net', Name: 'internal' }], replicas),
      ]}
    />
  );
  expect(button('Edge service api')).toBeInTheDocument();
  expect(screen.getByText('50 containers')).toBeInTheDocument();
  expect(screen.queryByRole('table')).toBeNull();
});

function sampled(dual = false, tcp = false) {
  const config: Traffic = {
    Installed: true,
    Revision: 1,
    ContainerID: 'app-1',
    Created: 10,
    NetworkMode: 'bridge',
    Status: 'Synced',
    Routes: [
      {
        ID: 'be',
        Kind: tcp ? 'tcp_dedicated' : 'http_dedicated',
        Address: '127.0.0.1',
        Port: 8080,
        HTTPSPort: dual ? 8443 : 0,
        Host: 'api.test',
        Path: '/',
        Maintenance: false,
        Redirect: false,
        Targets: [
          {
            StackID: 0,
            CreationDate: 0,
            Service: '',
            Address: 'web.test',
            Port: 80,
            Weight: 100,
            Backup: false,
            Canary: false,
            TLS: false,
          },
        ],
      },
    ],
  };
  const sample: Observed = {
    EndpointID: 1,
    Revision: 1,
    ContainerID: 'app-1',
    Window: 300,
    From: 700,
    SampledAt: 1000,
    Status: 'ok',
    Skipped: 0,
    Truncated: false,
    Routes: [
      {
        ID: 'be',
        Count: 84,
        Enabled: true,
        TCP: tcp,
        Bytes: 2048,
        DurationCount: 81,
        AverageMs: 8.9,
        P95Ms: 23,
        LastSeen: 999,
        CanaryCount: 0,
        Http2xx: tcp ? 0 : 84,
        Http3xx: 0,
        Http4xx: 0,
        Http5xx: 0,
      },
    ],
  };
  return (
    <MapPanel
      userId={1}
      updated={1}
      inventories={[addTraffic(snapshot, config, sample)]}
    />
  );
}

test('only highlights the unambiguous incoming path, and keeps the aggregate visible with multiple listeners', async () => {
  const user = userEvent.setup();
  const { container, rerender } = render(sampled());
  const route = button('Edge route api.test/');
  expect(route).toHaveTextContent('Observed · 84 req / 5m');
  expect(container.querySelectorAll('path[data-observed]')).toHaveLength(1);
  expect(container.querySelector('path[data-observed]')).toHaveTextContent(
    'HTTP :8080 → api.test/'
  );
  await user.click(route);
  const details = within(screen.getByLabelText('Observed route traffic'));
  expect(details.getByText(/HAProxy access logs/)).toBeVisible();
  expect(details.getByText('23 ms')).toBeVisible();
  expect(details.getByText('2.0 KiB')).toBeVisible();
  expect(details.getByText(/Upstream delivery/)).toBeVisible();
  rerender(sampled(true));
  expect(container.querySelector('path[data-observed]')).toBeNull();
  expect(screen.getByText('HTTP and HTTPS share this total.')).toBeVisible();
  expect(button('Edge route api.test/')).toHaveAttribute(
    'aria-pressed',
    'true'
  );
});

test('reports TCP session counts without HTTP metrics', async () => {
  const user = userEvent.setup();
  render(sampled(false, true));
  const route = button('Edge route TCP · 127.0.0.1:8080');
  expect(route).toHaveTextContent('84 sessions');
  await user.click(route);
  const details = within(screen.getByLabelText('Observed route traffic'));
  expect(details.getByText('Sessions/s')).toBeVisible();
  expect(details.queryByText(/2xx/)).toBeNull();
});
