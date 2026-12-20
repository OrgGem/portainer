import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { vi } from 'vitest';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { CollectorPanel } from './CollectorPanel';
import { RoutingProgress } from './routing';

const url = '/api/stacks/log-mappings/collector';
const docker = '/api/endpoints/2/docker/containers/json';
const id = 'a'.repeat(64);
const host = 'docker-remote';
const name = 'Payments';
const file = 'b'.repeat(64);
const external = {
  HostID: host,
  ContainerID: id,
  FileSHA: file,
  Running: true,
  HotReload: true,
  SyncState: 'Synced',
  AppliedRevision: 1,
  DesiredRevision: 1,
  InstalledImage: 'custom/vector-agent:latest',
  External: {
    Name: name,
    ContainerName: 'agent-and-vector',
    ImageID: 'sha256:' + 'c'.repeat(64),
    Config: { Type: 'volume', Source: 'config_store', ReadOnly: true },
    Data: { Type: 'volume', Source: 'data_store', ReadOnly: false },
    Exports: { Type: 'bind', Source: '/srv/vector/logs', ReadOnly: false },
  },
};
const candidate = {
  Id: id,
  Names: ['/agent-and-vector'],
  Image: external.InstalledImage,
  State: 'running',
  Mounts: [
    { Destination: '/config', Type: 'volume', Name: 'config_store', RW: false },
    {
      Destination: '/var/lib/vector',
      Type: 'volume',
      Name: 'data_store',
      RW: true,
    },
    {
      Destination: '/exports',
      Type: 'bind',
      Source: '/srv/vector/logs',
      RW: true,
    },
  ],
};

function setup() {
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[
        { ID: 2, Name: 'Remote', Agent: true },
        { ID: 3, Name: 'Other', Agent: true },
      ]}
      initial="2"
    />
  ));
  render(<Panel />);
  return userEvent.setup();
}

function button(name: string) {
  return screen.getByRole('button', { name });
}

function hasButton(name: string) {
  return screen.queryByRole('button', { name });
}

test('checks the selected running container and connects only after reviewing its exact config and mounts', async () => {
  const requests: unknown[] = [];
  let connected = false;
  let reads = 0;
  server.use(
    http.get(url, () =>
      HttpResponse.json(connected ? external : { HostID: host })
    ),
    http.get(docker, () => {
      reads += 1;
      return HttpResponse.json([
        candidate,
        { ...candidate, Id: 'stopped', Names: ['/stopped'], State: 'exited' },
        {
          ...candidate,
          Id: 'owned',
          Names: ['/owned'],
          Labels: { 'io.portainer.log-export.environment': '2' },
        },
      ]);
    }),
    http.post(url, async ({ request }) => {
      const query = new URL(request.url).searchParams;
      requests.push([Object.fromEntries(query), await request.json()]);
      connected = query.get('action') === 'connect';
      return HttpResponse.json(external);
    })
  );
  const user = setup();
  await screen.findByText('Install Vector');
  expect(reads).toBe(0);
  await user.click(button('Connect external Vector'));
  expect(hasButton('Install Vector')).toBeNull();
  expect(button('Check connection')).toBeDisabled();
  await user.click(screen.getByText('Prepare an external Vector'));
  expect(
    JSON.parse(screen.getByText(/"internal_metrics"/).textContent || '{}')
  ).toMatchObject({
    data_dir: '/var/lib/vector',
    timezone: 'UTC',
  });
  expect(
    screen.getByText('vector --config /config/managed.json')
  ).toBeVisible();
  await screen.findByRole('option', { name: /agent-and-vector/ });
  expect(screen.queryByRole('option', { name: /stopped|owned/ })).toBeNull();
  await user.selectOptions(screen.getByLabelText('Vector container'), id);
  expect(screen.getByText('config_store')).toBeVisible();
  expect(screen.getByText('/srv/vector/logs')).toBeVisible();
  expect(screen.getByText(id)).toBeVisible();
  expect(button('Check connection')).toBeDisabled();
  await user.type(screen.getByLabelText('Connection name'), '  Payments ');
  expect(hasButton('Connect Vector')).toBeNull();
  await user.click(button('Check connection'));
  expect(await screen.findByText('Connection checks passed')).toBeVisible();
  expect(connected).toBe(false);
  expect(screen.queryByText('View delivery and retention')).toBeNull();
  await user.click(button('Connect Vector'));
  expect(await screen.findByText('External Vector · Payments')).toBeVisible();
  expect(screen.getByText('data_store')).toBeVisible();
  expect(button('View delivery and retention')).toBeEnabled();
  expect(hasButton('Container settings')).toBeNull();
  expect(hasButton('Stop Vector')).toBeNull();
  const params = { hostId: host, environmentId: '2', containerId: id };
  expect(requests).toEqual([
    [{ ...params, action: 'check-external' }, { Name: name }],
    [
      { ...params, action: 'connect' },
      { Name: name, FileSHA: file },
    ],
  ]);
});

test('invalidates the check on changes and refuses a stale or failed preflight', async () => {
  let checks = 0;
  server.use(
    http.get(url, () => HttpResponse.json({ HostID: host })),
    http.get(docker, () =>
      HttpResponse.json([
        candidate,
        { ...candidate, Id: 'other', Names: ['/other'] },
      ])
    ),
    http.post(url, () => {
      checks += 1;
      if (checks === 3)
        return HttpResponse.json(
          { message: 'Inspect the config volume' },
          { status: 409 }
        );
      return HttpResponse.json(external);
    })
  );
  const user = setup();
  await user.click(
    await screen.findByRole('button', { name: 'Connect external Vector' })
  );
  await screen.findByRole('option', { name: /agent-and-vector/ });
  await user.selectOptions(screen.getByLabelText('Vector container'), id);
  await user.type(screen.getByLabelText('Connection name'), name);
  await user.click(button('Check connection'));
  await screen.findByText('Connection checks passed');
  await user.type(screen.getByLabelText('Connection name'), 'x');
  expect(hasButton('Connect Vector')).toBeNull();
  await user.selectOptions(screen.getByLabelText('Vector container'), 'other');
  const errors = vi.spyOn(console, 'error').mockImplementation(() => {});
  try {
    await user.click(button('Check connection'));
    await screen.findByRole('alert');
    expect(hasButton('Connect Vector')).toBeNull();
    await user.click(button('Check connection'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Inspect the config volume'
    );
    expect(hasButton('Connect Vector')).toBeNull();
    expect(errors).toHaveBeenCalledTimes(2);
  } finally {
    errors.mockRestore();
  }
  await user.click(button('Back to managed Vector'));
  expect(button('Install Vector')).toBeEnabled();
});

test('pauses and resumes log routes without container lifecycle controls and disconnects an idle registration', async () => {
  const actions: string[] = [];
  let current: object = external;
  server.use(
    http.get(url, () => HttpResponse.json(current)),
    http.post(url, ({ request }) => {
      const query = new URL(request.url).searchParams;
      expect(query.get('hostId')).toBe(host);
      expect(query.get('containerId')).toBe(id);
      const action = String(query.get('action'));
      actions.push(action);
      current =
        action === 'disconnect'
          ? { HostID: host }
          : action === 'stop'
            ? { ...external, Paused: true, SyncState: 'Paused' }
            : external;
      return HttpResponse.json(current);
    })
  );
  const user = setup();
  await user.click(
    await screen.findByRole('button', { name: 'Pause log routes' })
  );
  expect(screen.getByText(/container keeps running/)).toBeVisible();
  await user.click(button('Confirm'));
  expect(await screen.findByText('Routes paused')).toBeVisible();
  for (const label of [
    'Start Vector',
    'Stop Vector',
    'Change image',
    'Remove collector',
    'Install Vector',
    'Container settings',
  ]) {
    expect(hasButton(label)).toBeNull();
  }
  await user.click(button('Resume log routes'));
  await user.click(button('Confirm'));
  await user.click(
    await screen.findByRole('button', { name: 'Sync configuration' })
  );
  expect(screen.queryByText(/will restart/)).toBeNull();
  await user.click(button('Confirm'));
  await waitFor(() => expect(button('Disconnect Vector')).toBeEnabled());
  await user.click(button('Disconnect Vector'));
  await user.click(button('Confirm'));
  expect(
    await screen.findByRole('button', { name: 'Install Vector' })
  ).toBeEnabled();
  expect(actions).toEqual(['stop', 'start', 'sync', 'disconnect']);
});

test.each([
  { BlockingRules: ['abc'] },
  { PendingStop: true },
  { Offline: true },
  { ActiveRoutes: ['abc'] },
  {
    DailyWorkers: {
      abc: {
        Settings: { Pattern: 'test.log' },
        Output: '/daily',
        RuleVersion: 1,
      },
    },
  },
])(
  'withholds disconnect for busy or offline external collectors %j',
  async (state) => {
    server.use(
      http.get(url, () => HttpResponse.json({ ...external, ...state }))
    );
    setup();
    await screen.findByText('External Vector · Payments');
    expect(hasButton('Disconnect Vector')).toBeNull();
    expect(hasButton('Remove collector')).toBeNull();
  }
);

test('missing external container requires cleanup guidance and never offers reinstall', async () => {
  server.use(
    http.get(url, () =>
      HttpResponse.json({ ...external, Running: false, Missing: true })
    )
  );
  const user = setup();
  await user.click(
    await screen.findByRole('button', { name: 'Disconnect Vector' })
  );
  expect(screen.getByRole('alert')).toHaveTextContent(/stale managed.json/);
  expect(hasButton('Install Vector')).toBeNull();
});

test('a paused external container confirms stopped routes after the idle revision is acknowledged', async () => {
  const operation = { ID: 'op', Revision: 1 };
  server.use(
    http.get(url, () =>
      HttpResponse.json({
        ...external,
        Paused: true,
        SyncState: 'Paused',
        Request: operation,
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <RoutingProgress
      environmentId={2}
      request={{ ...operation, action: 'stop' }}
    />
  ));
  render(<Panel />);
  expect(screen.getByRole('status')).toBeVisible();
  await waitFor(() => expect(screen.queryByRole('status')).toBeNull());
});
