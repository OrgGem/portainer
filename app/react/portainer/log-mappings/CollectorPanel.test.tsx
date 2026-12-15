import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { CollectorPanel } from './CollectorPanel';

test('installs Vector only on the confirmed Agent host and shows shared routes', async () => {
  const url = '/api/stacks/log-mappings/collector';
  const actions: string[] = [];
  function status() {
    return HttpResponse.json({
      HostID: 'host-id',
      Problem: '',
      ContainerID: actions.length ? 'verified-container' : '',
      Running: actions.length > 0,
      Readers: actions.length ? { x: 1, y: 2 } : null,
    });
  }
  server.use(
    http.get(url, status),
    http.post(url, ({ request }) => {
      const q = new URL(request.url).searchParams;
      expect(q.get('environmentId')).toBe('2');
      expect(q.get('hostId')).toBe('host-id');
      actions.push(String(q.get('action')));
      return status();
    })
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  const install = await screen.findByRole('button', { name: 'Install Vector' });
  await user.click(install);
  expect(screen.getByText(/privileged access/)).toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: 'Cancel' }));
  expect(actions).toEqual([]);
  await user.click(install);
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  expect(
    await screen.findByText('3 configured replica routes')
  ).toBeInTheDocument();
  expect(actions).toEqual(['install']);
  expect(screen.getByRole('button', { name: 'Stop Vector' })).toBeEnabled();
  expect(screen.queryByRole('button', { name: 'Remove collector' })).toBeNull();
});

test('distinguishes a pending stop on Local from a confirmed revision', async () => {
  server.use(
    http.get('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json({
        HostID: 'host',
        ContainerID: 'vector',
        Running: true,
        HotReload: true,
        PendingStop: true,
        AppliedRevision: 2,
        DesiredRevision: 3,
        SyncState: 'Pending',
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 1, Name: 'Local', Managed: true }]}
      initial="1"
    />
  ));
  render(<Panel />);
  expect(
    await screen.findByText(/Configuration Pending stop/)
  ).toHaveTextContent('Applied revision 2 of 3');
  expect(screen.getByRole('alert')).toHaveTextContent('may still export');
  expect(screen.queryByText(/Synced/)).toBeNull();
  expect(
    screen.getByRole('button', { name: 'Sync configuration' })
  ).toBeEnabled();
});

test('Local migration checks do not switch the writer and explain blocked storage', async () => {
  const url = '/api/stacks/log-mappings/collector';
  const status = { HostID: 'docker-local', LocalPilot: true };
  const actions: string[] = [];
  server.use(
    http.get(url, () => HttpResponse.json(status)),
    http.post(url, ({ request }) => {
      actions.push(String(new URL(request.url).searchParams.get('action')));
      return HttpResponse.json({
        ...status,
        Preflight: {
          Rules: 3,
          Enabled: 1,
          Routes: 2,
          Destinations: 1,
          Policies: 1,
          Archives: 0,
          LimitBytes: 104857600,
          RemainingBytes: 2097152,
          Blockers: actions.length === 1 ? ['Check the shared directory'] : [],
        },
      });
    })
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 1, Name: 'Local', CollectorEligible: true }]}
      initial="1"
    />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole('button', { name: 'Check migration' })
  );
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Check the shared directory'
  );
  expect(screen.queryByRole('button', { name: 'Switch to Vector' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Install Vector' })).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Check migration' }));
  await user.click(
    await screen.findByRole('button', { name: 'Switch to Vector' })
  );
  expect(screen.getByText(/retained Docker history/)).toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: 'Cancel' }));
  expect(actions).toEqual(['preflight', 'preflight']);
});

test('a rolled back revision cannot be confirmed as a successful transfer', async () => {
  server.use(
    http.get('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json({
        HostID: 'local',
        ContainerID: 'collector',
        Migration: 'Review',
        Running: true,
        HotReload: true,
        AppliedRevision: 2,
        DesiredRevision: 3,
        SyncState: 'Rolled back',
        Problem: 'The previous revision is active',
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 1, Name: 'Local', Managed: true }]}
      initial="1"
    />
  ));
  render(<Panel />);
  expect(
    await screen.findByText(/Configuration Rolled back/)
  ).toHaveTextContent('Applied revision 2 of 3');
  expect(screen.queryByRole('button', { name: 'Confirm output' })).toBeNull();
});

test.each(['Pending', 'Needs review', 'Completed'])(
  'Local replay %s gates confirmation and planned return',
  async (ReplayState) => {
    server.use(
      http.get('/api/stacks/log-mappings/collector', () =>
        HttpResponse.json({
          HostID: 'local',
          ContainerID: 'collector',
          Migration: 'Review',
          LocalExportRoot: '/fixture',
          Running: true,
          HotReload: true,
          AppliedRevision: 2,
          DesiredRevision: 2,
          SyncState: 'Synced',
          ReplayState,
          ReplayRows: 12,
        })
      )
    );
    const Panel = withTestQueryProvider(() => (
      <CollectorPanel
        environments={[{ ID: 1, Name: 'Local', Managed: true }]}
        initial="1"
      />
    ));
    render(<Panel />);
    await screen.findByText(/Docker replay/);
    const confirm = screen.queryByRole('button', { name: 'Confirm output' });
    const planned = screen.queryByRole('button', { name: /Schedule return/ });
    const completed = ReplayState === 'Completed';
    expect(!!screen.queryByText(/12 rows recovered/)).toBe(completed);
    expect(!!confirm).toBe(completed);
    expect(!!planned).toBe(completed);
    expect(screen.getByRole('button', { name: 'Stop Vector' })).toBeEnabled();
  }
);

test('lists queued and enabled rules before removing a paused collector', async () => {
  server.use(
    http.get('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json({
        HostID: 'host',
        ContainerID: 'vector',
        Paused: true,
        Running: false,
        SyncState: 'Paused',
        BlockingRules: ['rule-a', 'rule-b'],
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 1, Name: 'host', Managed: true }]}
      initial="1"
    />
  ));
  render(<Panel />);
  await userEvent
    .setup()
    .click(await screen.findByText('2 rules blocking removal'));
  expect(screen.getByText('rule-b')).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Remove collector' })).toBeNull();
});

test('shows operator queue limits, overflow and the Host worker requirement', async () => {
  server.use(
    http.get('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json({
        HostID: 'remote',
        Storage: {
          HostWorker: true,
          Host: { DiskMiB: 300, WhenFull: 'block' },
          Loki: { DiskMiB: 400, WhenFull: 'drop_newest' },
        },
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  expect(
    await screen.findByText(/Host · 300 MiB on disk · Block when full/)
  ).toBeInTheDocument();
  expect(
    screen.getByText(/Loki · 400 MiB on disk · Drop new events/)
  ).toBeInTheDocument();
  expect(screen.getByText(/Run the storage worker/)).toBeInTheDocument();
});

test('binds a confirmed image change to the paused collector and refreshes the installed version', async () => {
  const url = '/api/stacks/log-mappings/collector';
  let changed = false;
  function status() {
    return HttpResponse.json({
      HostID: 'remote',
      ContainerID: changed ? 'new' : 'old',
      ImageVersion: changed ? '0.63.0' : '0.62.0',
      Paused: true,
      Running: false,
      SyncState: 'Paused',
      AppliedRevision: 2,
      DesiredRevision: 2,
      Storage: { HostWorker: true },
    });
  }
  server.use(
    http.get(url, status),
    http.post(url, ({ request }) => {
      const query = new URL(request.url).searchParams;
      expect(query.get('containerId')).toBe('old');
      expect(query.get('hostId')).toBe('remote');
      expect(query.get('action')).toBe('upgrade');
      changed = true;
      return status();
    })
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole('button', { name: 'Upgrade to 0.63.0' })
  );
  expect(screen.getByText(/Bind it to the new container/)).toBeVisible();
  expect(changed).toBe(false);
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  expect(await screen.findByText('Vector 0.63.0')).toBeVisible();
  expect(
    screen.getByRole('button', { name: 'Downgrade to 0.62.0' })
  ).toBeVisible();
});

test('separates synced configuration from rules without readers during replacement', async () => {
  const state = {
    HostID: 'host',
    ContainerID: 'vector',
    SyncState: 'Synced',
    Running: true,
    BlockingRules: ['active-rule', 'waiting-rule'],
    Readers: { 'active-rule': 2, 'waiting-rule': 0 },
  };
  server.use(
    http.get('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json(state)
    )
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  const alert = await screen.findByRole('alert');
  expect(alert).toHaveTextContent('no active readers');
  expect(alert).toHaveTextContent('waiting-rule');
  expect(alert).not.toHaveTextContent('active-rule');
  state.Readers['waiting-rule'] = 1;
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Refresh' }));
  expect(await screen.findByText('3 configured replica routes')).toBeVisible();
  expect(screen.queryByRole('alert')).toBeNull();
});

test('accepts nanosecond int64 handoff timestamps through Zod validation', async () => {
  let scheduledReturn = false;
  server.use(
    http.get('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json({
        HostID: 'local',
        ContainerID: 'collector',
        Migration: 'Review',
        LocalExportRoot: '/fixture',
        LocalLimit: 1073741824,
        CutoverAt: 1770000000000000000,
        LastLegacyEvent: 1769999999000000000,
        ReplayStarted: 1769999998000000000,
        ReturnAt: scheduledReturn ? 1770000005000000000 : 0,
        Running: true,
        HotReload: true,
        AppliedRevision: 2,
        DesiredRevision: 2,
        SyncState: 'Synced',
        ReplayState: 'Completed',
        ReplayRows: 4,
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 1, Name: 'Local', Managed: true }]}
      initial="1"
    />
  ));
  render(<Panel />);
  expect(
    await screen.findByText(/Docker replay completed · 4 rows recovered/)
  ).toBeVisible();
  expect(screen.getByText(/Switch boundary/)).toBeVisible();
  expect(screen.getByRole('button', { name: 'Confirm output' })).toBeEnabled();
  scheduledReturn = true;
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Refresh' }));
  expect(await screen.findByText(/Switch boundary/)).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Confirm output' })).toBeNull();
});

test('installs Vector from a local vector image selection or custom image text', async () => {
  const url = '/api/stacks/log-mappings/collector';
  const requests: { action: string | null; image: string | null }[] = [];
  let installed = '';
  server.use(
    http.get(url, () =>
      HttpResponse.json({
        HostID: 'host-id',
        ContainerID: installed ? 'vec-1' : '',
        InstalledImage: installed,
        AvailableImages: [
          'registry.local:5000/infra/vector:0.63.0-alpine',
          'timberio/vector:0.63.0-alpine',
        ],
        Running: !!installed,
      })
    ),
    http.post(url, ({ request }) => {
      const q = new URL(request.url).searchParams;
      requests.push({ action: q.get('action'), image: q.get('image') });
      installed = q.get('image') || '';
      return HttpResponse.json({
        HostID: 'host-id',
        ContainerID: 'vec-1',
        InstalledImage: installed,
        Running: true,
      });
    })
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  const select = await screen.findByLabelText('Local Vector image');
  await user.selectOptions(
    select,
    'registry.local:5000/infra/vector:0.63.0-alpine'
  );
  const input = screen.getByLabelText('Vector image');
  expect(input).toHaveValue('registry.local:5000/infra/vector:0.63.0-alpine');

  // Invalid image with spaces or URL scheme blocks Install Vector
  await user.clear(input);
  await user.type(input, 'bad image name');
  expect(screen.getByRole('button', { name: 'Install Vector' })).toBeDisabled();
  expect(screen.getByRole('alert')).toHaveTextContent('without spaces');

  await user.clear(input);
  await user.type(input, 'https://my-registry.vn/custom/vector:0.64.0-alpine');
  expect(screen.getByRole('button', { name: 'Install Vector' })).toBeDisabled();
  expect(screen.getByRole('alert')).toHaveTextContent('URL scheme');

  // Custom image text enables Install Vector and passes image query param
  await user.clear(input);
  await user.type(input, 'my-registry.vn/custom/vector:0.64.0-alpine');
  await user.click(screen.getByRole('button', { name: 'Install Vector' }));
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  expect(
    await screen.findByText('my-registry.vn/custom/vector:0.64.0-alpine')
  ).toBeVisible();
  expect(requests).toEqual([
    { action: 'install', image: 'my-registry.vn/custom/vector:0.64.0-alpine' },
  ]);
});

test('changes image on a paused custom collector via Change image', async () => {
  const url = '/api/stacks/log-mappings/collector';
  let currentImage = 'registry.local/vector:0.63.0-alpine';
  const calls: {
    action: string | null;
    image: string | null;
    containerId: string | null;
  }[] = [];
  function state() {
    return HttpResponse.json({
      HostID: 'remote',
      ContainerID: 'vec-old',
      InstalledImage: currentImage,
      AvailableImages: [
        'registry.local/vector:0.63.0-alpine',
        'registry.local/vector:0.64.0-alpine',
      ],
      Paused: true,
      Running: false,
      SyncState: 'Paused',
      AppliedRevision: 2,
      DesiredRevision: 2,
    });
  }
  server.use(
    http.get(url, state),
    http.post(url, ({ request }) => {
      const q = new URL(request.url).searchParams;
      calls.push({
        action: q.get('action'),
        image: q.get('image'),
        containerId: q.get('containerId'),
      });
      if (q.get('image')) currentImage = String(q.get('image'));
      return state();
    })
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  await user.click(await screen.findByRole('button', { name: 'Change image' }));
  expect(screen.getByRole('button', { name: 'Confirm' })).toBeDisabled();
  await user.selectOptions(
    screen.getByLabelText('Local Vector image'),
    'registry.local/vector:0.64.0-alpine'
  );
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  expect(
    await screen.findByText('registry.local/vector:0.64.0-alpine')
  ).toBeVisible();
  expect(calls).toEqual([
    {
      action: 'upgrade',
      containerId: 'vec-old',
      image: 'registry.local/vector:0.64.0-alpine',
    },
  ]);
});

test('shows reused image on Missing reinstall and resets preflight when image changes', async () => {
  server.use(
    http.get('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json({
        HostID: 'host-missing',
        ContainerID: 'gone-id',
        Missing: true,
        InstalledImage: 'registry.local/vector:0.63.0-alpine',
      })
    )
  );
  const MissingPanel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  const { unmount } = render(<MissingPanel />);
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole('button', { name: 'Install Vector' })
  );
  expect(
    screen.getAllByText('registry.local/vector:0.63.0-alpine').length
  ).toBeGreaterThanOrEqual(2);
  expect(screen.queryByText(/Default \(timberio/)).toBeNull();
  unmount();

  // Changing image after preflight clears stale Local migration checks
  server.use(
    http.get('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json({ HostID: 'docker-local', LocalPilot: true })
    ),
    http.post('/api/stacks/log-mappings/collector', () =>
      HttpResponse.json({
        HostID: 'docker-local',
        LocalPilot: true,
        Preflight: {
          Rules: 1,
          Enabled: 1,
          Routes: 1,
          Destinations: 1,
          Policies: 0,
          Archives: 0,
          LimitBytes: 104857600,
          RemainingBytes: 52428800,
          Blockers: [],
        },
      })
    )
  );
  const LocalPanel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 1, Name: 'Local', CollectorEligible: true }]}
      initial="1"
    />
  ));
  render(<LocalPanel />);
  await user.click(
    await screen.findByRole('button', { name: 'Check migration' })
  );
  expect(
    await screen.findByRole('button', { name: 'Switch to Vector' })
  ).toBeVisible();
  await user.type(
    screen.getByLabelText('Vector image'),
    'registry.local/vector:0.64.0-alpine'
  );
  expect(screen.queryByRole('button', { name: 'Switch to Vector' })).toBeNull();
});

test('updates a paused collector using only resources from its Agent and preserves masked variables', async () => {
  const user = userEvent.setup();
  const url = '/api/stacks/log-mappings/collector';
  const state = {
    HostID: 'host',
    ContainerID: 'paused',
    Paused: true,
    SyncState: 'Paused',
    DesiredRevision: 3,
    AppliedRevision: 3,
    Runtime: { Env: [{ Name: 'ZONE', Keep: true }] },
  };
  const posted: unknown[] = [];
  server.use(
    http.get(url, () => HttpResponse.json(state)),
    http.get('/api/endpoints/2/docker/networks', () =>
      HttpResponse.json([
        { Name: 'gateway', Id: 'bridge-id', Scope: 'local', Driver: 'bridge' },
        { Name: 'host', Id: 'host-id', Scope: 'local', Driver: 'host' },
        {
          Name: 'portainer-ingress-pt-app',
          Id: 'owned',
          Scope: 'local',
          Driver: 'bridge',
        },
      ])
    ),
    http.get('/api/endpoints/2/docker/volumes', () =>
      HttpResponse.json({
        Volumes: [{ Name: 'app-data' }, { Name: 'portainer-vector-private' }],
      })
    ),
    http.post(url, async ({ request }) => {
      const params = new URL(request.url).searchParams;
      posted.push([
        params.get('action'),
        params.get('containerId'),
        await request.json(),
      ]);
      return HttpResponse.json(state);
    })
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  await user.click(
    await screen.findByRole('button', { name: 'Container settings' })
  );
  await screen.findByRole('option', { name: 'gateway' });
  expect(screen.queryByRole('option', { name: 'host' })).toBeNull();
  expect(screen.queryByText('portainer-ingress-pt-app')).toBeNull();
  await user.selectOptions(
    screen.getByLabelText('Docker network'),
    'bridge-id'
  );
  await user.click(screen.getByText('+ Add mount'));
  const save = screen.getByRole('button', { name: 'Save container settings' });
  expect(save).toBeDisabled();
  expect(
    screen.queryByRole('option', { name: 'portainer-vector-private' })
  ).toBeNull();
  await user.selectOptions(screen.getByLabelText('Volume'), 'app-data');
  await user.type(screen.getByLabelText('Container path'), '/mnt/data');
  await user.click(screen.getByText('+ Add variable'));
  await user.type(screen.getAllByLabelText('Variable name')[1], 'TZ');
  await user.type(screen.getAllByLabelText('Value')[1], 'UTC');
  expect(screen.getByRole('button', { name: 'Start Vector' })).toBeDisabled();
  await user.click(save);
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  await waitFor(() => expect(posted).toHaveLength(1));
  expect(posted).toEqual([
    [
      'configure',
      'paused',
      {
        Network: 'gateway',
        NetworkID: 'bridge-id',
        Mounts: [
          {
            Type: 'volume',
            Source: 'app-data',
            Target: '/mnt/data',
            ReadOnly: true,
          },
        ],
        Env: [
          { Name: 'ZONE', Keep: true },
          { Name: 'TZ', Value: 'UTC' },
        ],
      },
    ],
  ]);
});

test('keeps configure and remove recovery actions usable when a paused collector has runtime drift', async () => {
  const user = userEvent.setup();
  const url = '/api/stacks/log-mappings/collector';
  const posted: unknown[] = [];
  server.use(
    http.get(url, () =>
      HttpResponse.json({
        HostID: 'host',
        ContainerID: 'paused-drifted',
        Paused: true,
        Running: false,
        SyncState: 'Paused',
        DesiredRevision: 2,
        AppliedRevision: 2,
        Problem:
          'Vector container settings changed. Check the container mounts, environment and network',
        Runtime: { Env: [{ Name: 'ZONE', Keep: true }] },
      })
    ),
    http.get('/api/endpoints/2/docker/networks', () => HttpResponse.json([])),
    http.get('/api/endpoints/2/docker/volumes', () =>
      HttpResponse.json({ Volumes: [] })
    ),
    http.post(url, async ({ request }) => {
      const params = new URL(request.url).searchParams;
      posted.push([params.get('action'), await request.json()]);
      return HttpResponse.json({
        HostID: 'host',
        ContainerID: 'paused-fixed',
        Paused: true,
        Running: false,
        SyncState: 'Paused',
        DesiredRevision: 2,
        AppliedRevision: 2,
      });
    })
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  expect(
    await screen.findByText(/Vector container settings changed/)
  ).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Start Vector' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Change image' })).toBeNull();
  expect(
    screen.getByRole('button', { name: 'Remove collector' })
  ).toBeEnabled();
  const save = screen.getByRole('button', { name: 'Save container settings' });
  expect(save).toBeEnabled();
  await user.click(save);
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  await waitFor(() => expect(posted).toHaveLength(1));
  expect(posted).toEqual([
    ['configure', { Env: [{ Name: 'ZONE', Keep: true }] }],
  ]);
});

test('canceling an invalid change-image input does not block confirming another collector action', async () => {
  const user = userEvent.setup();
  const url = '/api/stacks/log-mappings/collector';
  server.use(
    http.get(url, () =>
      HttpResponse.json({
        HostID: 'host',
        ContainerID: 'paused-1',
        InstalledImage: 'timberio/vector:0.63.0-alpine',
        ImageVersion: '0.63.0',
        Paused: true,
        Running: false,
        SyncState: 'Paused',
        DesiredRevision: 1,
        AppliedRevision: 1,
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  await user.click(await screen.findByRole('button', { name: 'Change image' }));
  await user.type(screen.getByLabelText('Vector image'), 'invalid image');
  expect(screen.getByRole('button', { name: 'Confirm' })).toBeDisabled();
  await user.click(screen.getByRole('button', { name: 'Cancel' }));
  await user.click(screen.getByRole('button', { name: 'Start Vector' }));
  expect(screen.getByRole('button', { name: 'Confirm' })).toBeEnabled();
});
