import {
  act,
  fireEvent,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react';
import { HttpResponse } from 'msw';
import { vi } from 'vitest';

import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';

import { NetworkMapView } from './NetworkMapView';
import { Observed } from './observed';

const base = '/api/endpoints/1';
const gateway = {
  Installed: true,
  Status: 'Synced',
  ContainerID: 'gateway',
  Revision: 3,
  NetworkMode: 'bridge',
  Created: 1,
  Routes: [
    {
      ID: 'be_shop',
      Address: '127.0.0.1',
      Port: 8181,
      Kind: 'compose',
      Host: 'shop.test',
      Path: '/',
      Targets: [
        {
          StackID: 9,
          CreationDate: 7,
          Service: 'api',
          Port: 8080,
          Weight: 100,
        },
      ],
    },
  ],
};
function sample(seconds: number): Observed {
  return {
    EndpointID: 1,
    Window: seconds,
    SampledAt: 7200,
    From: 7200 - seconds,
    Revision: 3,
    ContainerID: 'gateway',
    Status: 'ok',
    Skipped: 0,
    Truncated: false,
    Routes: [
      {
        ID: 'be_shop',
        Enabled: true,
        TCP: false,
        Count: 13,
        Bytes: 3040,
        CanaryCount: 0,
        AverageMs: 4,
        DurationCount: 13,
        P95Ms: 12,
        Http2xx: 10,
        Http3xx: 0,
        Http4xx: 2,
        Http5xx: 1,
        LastSeen: 7185,
      },
    ],
  };
}
function setup() {
  const calls: string[] = [];
  server.use(
    http.get('/api/endpoints', () =>
      HttpResponse.json([{ Id: 1, Name: 'Local', Type: 1 }])
    ),
    http.get(base + '/docker/networks', () => {
      calls.push('networks');
      return HttpResponse.json([]);
    }),
    http.get(base + '/docker/containers/json', () => {
      calls.push('containers');
      return HttpResponse.json([
        { Id: 'gateway', State: 'running', Names: ['/gateway'] },
        {
          Id: 'api',
          Names: ['/api'],
          State: 'running',
          Labels: {
            'com.docker.compose.project': 'shop',
            'com.docker.compose.service': 'api',
          },
        },
      ]);
    }),
    http.get(base + '/topology', ({ request }) => {
      const layers = new URL(request.url).searchParams.get('layers') || '';
      calls.push(layers);
      return HttpResponse.json({
        EndpointID: 1,
        SampledAt: 7200,
        Unavailable: [],
        Stacks: [{ ID: 9, Name: 'shop', CreationDate: 7, Status: 1 }],
        Traffic: gateway,
        History: layers.includes('history')
          ? [gateway, { ...gateway, Revision: 2, Routes: [] }]
          : undefined,
      });
    }),
    http.get(base + '/topology/observed', ({ request }) => {
      const seconds = Number(new URL(request.url).searchParams.get('window'));
      calls.push('window ' + seconds);
      return HttpResponse.json(sample(seconds));
    })
  );
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(NetworkMapView))
  );
  render(<View />);
  return calls;
}

function click(name: string) {
  fireEvent.click(screen.getByRole('button', { name }));
}
function observedTable() {
  return screen.findByRole('table', { name: 'Observed routes on Local #1' });
}
test('history alone never opens access logs and switching windows only fetches aggregate counts', async () => {
  const calls = setup();
  await screen.findByRole('button', { name: 'Observed' });
  expect(calls.sort()).toEqual(['containers', 'networks']);
  click('Changes');
  expect(await screen.findByText('Added')).toBeVisible();
  expect(calls.slice(2)).toEqual(['stacks,traffic,history']);
  click('Observed');
  const table = await observedTable();
  expect(within(table).getByText('12 ms')).toBeVisible();
  expect(screen.getByRole('button', { name: 'HAProxy' })).toBeDisabled();
  fireEvent.change(screen.getByLabelText('Observation window'), {
    target: { value: '60' },
  });
  expect(within(await observedTable()).getByText('0.22 req/s')).toBeVisible();
  expect(calls.slice(3)).toEqual(['window 300', 'window 60']);
  click('Changes');
  const button = within(await observedTable()).getByRole('button', {
    name: 'Show shop.test/ on map',
  });
  fireEvent.click(button);
  expect(screen.getByLabelText('Focus scope')).toHaveValue('two');
  expect(
    screen.getByRole('button', { name: 'Local service api' })
  ).toBeVisible();
  expect(calls.slice(5)).toEqual(['stacks,traffic']);
  click('Clear layers');
  expect(screen.queryByLabelText('Observed traffic')).toBeNull();
  expect(
    screen.queryByRole('button', { name: 'Local route shop.test/' })
  ).toBeNull();
});

test('missing logs do not hide the applied route and a mismatched window is never merged', async () => {
  setup();
  await screen.findByRole('button', { name: 'Observed' });
  server.use(
    http.get(
      base + '/topology/observed',
      () => new HttpResponse(null, { status: 503 }),
      { once: true }
    )
  );
  click('Observed');
  expect(await screen.findByText(/Access logs unavailable/)).toBeVisible();
  expect(
    screen.getByRole('button', { name: 'Local route shop.test/' })
  ).toBeVisible();
  server.use(
    http.get(base + '/topology/observed', () => HttpResponse.json(sample(60)))
  );
  click('Refresh');
  await waitFor(() => expect(screen.queryByText('Loading layers…')).toBeNull());
  expect(screen.queryByLabelText(/Observed routes on/)).toBeNull();
  expect(
    screen.getByRole('button', { name: 'Local route shop.test/' })
  ).toBeVisible();
});

test('revoking access to the observation endpoint evicts previously resolved configuration', async () => {
  setup();
  await screen.findByRole('button', { name: 'Observed' });
  click('Observed');
  await observedTable();
  server.use(
    http.get(
      base + '/topology/observed',
      () => new HttpResponse(null, { status: 403 })
    )
  );
  click('Refresh');
  expect(
    await screen.findByText(/Inventory unavailable for Local/)
  ).toBeVisible();
  expect(screen.queryByText(/shop.test/)).toBeNull();
  expect(screen.queryByLabelText('Observed traffic')).toBeNull();
});

test('auto refresh waits 30 seconds after the last observation has settled', async () => {
  vi.useFakeTimers();
  const visible = vi
    .spyOn(document, 'visibilityState', 'get')
    .mockReturnValue('visible');
  async function advance(ms: number) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  }
  try {
    const calls = setup();
    server.use(
      http.get(base + '/topology/observed', async () => {
        calls.push('observation');
        await new Promise((resolve) => {
          setTimeout(resolve, 5000);
        });
        return HttpResponse.json(sample(300));
      })
    );
    await advance(100);
    click('Observed');
    fireEvent.change(screen.getByLabelText('Auto-refresh'), {
      target: { value: '30000' },
    });
    await advance(34000);
    expect(calls.filter((x) => x === 'observation')).toHaveLength(1);
    expect(calls.filter((x) => x === 'networks')).toHaveLength(1);
    await advance(1200);
    expect(calls.filter((x) => x === 'observation')).toHaveLength(2);
    visible.mockReturnValue('hidden');
    await advance(70000);
    expect(calls.filter((x) => x === 'observation')).toHaveLength(2);
  } finally {
    visible.mockRestore();
    vi.useRealTimers();
  }
});
