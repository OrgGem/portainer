import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';

import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';

import { NetworkMapView } from './NetworkMapView';

const endpoint = { Id: 1, Name: 'Local', Type: 1 };
const base = '/api/endpoints/1';
const managed = { ID: 2, CreationDate: 77, Name: 'shop', Status: 1 };
const rule = {
  ID: 'ship',
  SourceID: 'stack/2/77',
  Service: 'web',
  DestinationID: 'local',
  Kind: 'Host',
  Enabled: true,
  Status: 'Enabled',
};
const snapshot = {
  EndpointID: 1,
  SampledAt: 5,
  Unavailable: [],
  Stacks: [managed],
  Logs: { Managed: true, ContainerID: '', SyncState: 'Pending', Rules: [rule] },
};
function setup() {
  const calls: string[] = [];
  server.use(
    http.get('/api/endpoints', () => HttpResponse.json([endpoint])),
    http.get(base + '/docker/networks', () => {
      calls.push('networks');
      return HttpResponse.json([]);
    }),
    http.get(base + '/docker/containers/json', () => {
      calls.push('containers');
      return HttpResponse.json([
        {
          Id: 'web',
          Names: ['/app'],
          Labels: {
            'com.docker.compose.project': 'shop',
            'com.docker.compose.service': 'web',
          },
          Mounts: [
            {
              Name: 'site',
              Type: 'volume',
              Destination: '/site',
              RW: false,
              Source: '/host/secret',
            },
          ],
        },
      ]);
    }),
    http.get(base + '/docker/volumes', () => {
      calls.push('volumes');
      return HttpResponse.json({
        Volumes: [{ Name: 'site', Driver: 'local' }],
      });
    }),
    http.get(base + '/topology', ({ request }) => {
      calls.push(new URL(request.url).searchParams.get('layers') || 'missing');
      return HttpResponse.json(snapshot);
    })
  );
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(NetworkMapView))
  );
  render(<View />);
  return { user: userEvent.setup(), calls };
}
function button(name: string) {
  return screen.findByRole('button', { name });
}
test('loads storage and saved log layers on demand with no container inspect or new Docker list calls', async () => {
  const { user, calls } = setup();
  await button('Local service web');
  expect(calls.sort()).toEqual(['containers', 'networks']);
  await user.click(await button('Volumes'));
  await user.click(await button('Local volume site'));
  expect(
    screen.getByText('/site · RO', { selector: 'span' })
  ).toBeInTheDocument();
  expect(screen.queryByText('/host/secret')).toBeNull();
  await user.click(await button('Clear layers'));
  await user.click(await button('Vector'));
  await user.click(await button('Local collector Vector · web'));
  expect(screen.getByText('Open log mappings')).toBeVisible();
  expect(calls).toEqual(['containers', 'networks', 'volumes', 'stacks,logs']);
  await user.click(await button('Local service web'));
  expect(screen.getByText('Open stack #2')).toBeVisible();
  server.use(
    http.get(base + '/topology', () =>
      HttpResponse.json({ ...snapshot, Logs: { ...snapshot.Logs, Rules: [] } })
    )
  );
  await user.click(await button('Refresh'));
  await waitFor(() =>
    expect(
      screen.queryByRole('button', { name: 'Local collector Vector · web' })
    ).toBeNull()
  );
  expect(await button('Local service web')).toBeVisible();
});
test('an unavailable layer leaves the original Docker inventory accessible', async () => {
  const { user } = setup();
  server.use(
    http.get(base + '/topology', () =>
      HttpResponse.json({
        ...snapshot,
        Logs: undefined,
        Unavailable: ['traffic'],
      })
    )
  );
  await user.click(await button('HAProxy'));
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Unavailable: HAProxy'
  );
  expect(await button('Local service web')).toBeVisible();
});
test('permission withdrawal discards the cached environment rather than exposing it when changing layers', async () => {
  const { user } = setup();
  server.use(
    http.get(base + '/topology', () => new HttpResponse(null, { status: 403 }))
  );
  await button('Local service web');
  await user.click(await button('Vector'));
  await screen.findByText(/Inventory unavailable for Local/);
  expect(
    screen.queryByRole('button', { name: 'Local service web' })
  ).toBeNull();
  expect(screen.queryByText('Clear layers')).toBeNull();
});
