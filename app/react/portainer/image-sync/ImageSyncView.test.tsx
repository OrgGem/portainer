import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { createMockEnvironment } from '@/react-tools/test-mocks';
import { EnvironmentType } from '@/react/portainer/environments/types';

import { percentDone, usableTags } from './format';
import { JobList } from './JobList';
import { SyncForm } from './SyncForm';

const environments = [
  createMockEnvironment({
    Id: 1,
    Name: 'build',
    Type: EnvironmentType.AgentOnDocker,
  }),
  createMockEnvironment({
    Id: 2,
    Name: 'prod',
    Type: EnvironmentType.AgentOnDocker,
  }),
];

function setup(action = 'copy') {
  const requests: { path: string; body: unknown }[] = [];
  server.use(
    http.get('/api/endpoints', () =>
      HttpResponse.json(environments, {
        headers: { 'x-total-count': String(environments.length) },
      })
    ),
    http.get('/api/settings', () =>
      HttpResponse.json({ ImageSyncBandwidthMBps: 12 })
    ),
    http.get('/api/docker/1/images', () =>
      HttpResponse.json([
        {
          id: 'sha256:app',
          size: 2000,
          tags: ['app:1', 'app@sha256:abc'],
        },
        { id: 'sha256:none', size: 10, tags: ['<none>:<none>'] },
      ])
    ),
    http.post('/api/image_sync/:action', async ({ request, params }) => {
      const body = await request.json();
      requests.push({ path: String(params.action), body });
      const item = {
        ImageID: 'sha256:app',
        Tags: ['app:1'],
        TargetID: 2,
        TargetName: 'prod',
        Action: action,
        SharedLayers: 3,
        Layers: 4,
      };
      return HttpResponse.json(
        params.action === 'plan' ? [item] : { ID: 'job', Items: [item] }
      );
    }),
    http.get('/api/image_sync/jobs', () => HttpResponse.json([]))
  );
  const Form = withTestQueryProvider(withTestRouter(SyncForm));
  render(<Form />);
  return requests;
}

async function select() {
  const source = await screen.findByLabelText('Source environment');
  fireEvent.keyDown(source, { key: 'ArrowDown' });
  fireEvent.click(await screen.findByRole('option', { name: 'build' }));
  fireEvent.click(await screen.findByLabelText('app:1 (2 kB)'));
  fireEvent.click(screen.getByLabelText('prod'));
}

function check() {
  return screen.getByRole('button', { name: 'Check destinations' });
}

function start() {
  return screen.getByRole('button', { name: 'Start sync' });
}

test('copies the selected tags only after checking the destinations', async () => {
  const requests = setup();
  expect(await screen.findByText(/limited to 12 MB\/s/)).toBeVisible();
  await select();
  // Untagged images and digest references cannot be given to a copy.
  expect(screen.queryByText(/none|sha256/)).not.toBeInTheDocument();
  expect(start()).toBeDisabled();

  fireEvent.click(check());
  expect(
    await screen.findByText('3 of 4 layers are already there')
  ).toBeVisible();
  await waitFor(() => expect(start()).toBeEnabled());
  fireEvent.click(start());

  const body = {
    SourceEndpointID: 1,
    TargetEndpointIDs: [2],
    Images: [{ ID: 'sha256:app', Tags: ['app:1'] }],
    OverwriteTags: false,
  };
  await waitFor(() =>
    expect(requests).toEqual([
      { path: 'plan', body },
      { path: 'jobs', body },
    ])
  );
});

test('a changed selection needs a new check', async () => {
  setup();
  await select();
  fireEvent.click(check());
  await waitFor(() => expect(start()).toBeEnabled());
  fireEvent.click(
    screen.getByLabelText(
      'Replace a tag that names another image on a destination'
    )
  );
  expect(start()).toBeDisabled();
});

test('cannot start when no destination would change', async () => {
  setup('present');
  await select();
  fireEvent.click(check());
  expect(await screen.findByText('Already there')).toBeVisible();
  expect(start()).toBeDisabled();
});

test('shows the progress of a running job and cancels it', async () => {
  let cancelled = '';
  server.use(
    http.get('/api/image_sync/jobs', () =>
      HttpResponse.json([
        {
          ID: 'j1',
          Status: 'running',
          SourceName: 'build',
          CreatedBy: 'admin',
          Created: 1,
          BandwidthMBps: 4,
          Items: [
            {
              ImageID: 'sha256:app',
              Tags: ['app:1'],
              TargetID: 2,
              TargetName: 'prod',
              Status: 'running',
              Action: 'copy',
              Sent: 5_000_000,
              Total: 20_000_000,
              Wire: 2_000_000,
              Started: 1,
            },
          ],
        },
      ])
    ),
    http.post('/api/image_sync/jobs/:id/cancel', ({ params }) => {
      cancelled = String(params.id);
      return new HttpResponse(null, { status: 204 });
    })
  );
  const List = withTestQueryProvider(withTestRouter(JobList));
  render(<List />);

  expect(await screen.findByText('25%')).toBeVisible();
  expect(
    screen.getByText(/5 MB of 20 MB · 2 MB over the network/)
  ).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Cancel this job' }));
  await waitFor(() => expect(cancelled).toBe('j1'));
});

test('never reports a transfer complete before the destination does', () => {
  expect(percentDone({ Status: 'running', Sent: 20, Total: 20 })).toBe(99);
  expect(percentDone({ Status: 'running', Sent: 20 })).toBeUndefined();
  expect(percentDone({ Status: 'done' })).toBe(100);
  expect(usableTags(['a:1', 'a@sha256:1', '<none>:<none>'])).toEqual(['a:1']);
});
