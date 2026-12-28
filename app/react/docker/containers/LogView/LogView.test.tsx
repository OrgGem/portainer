import {
  focusManager,
  QueryClient,
  useQueryClient,
} from '@tanstack/react-query';
import { act, render, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { notifyError } from '@/portainer/services/notifications';
import { queryClient } from '@/react-tools/react-query';
import { createMockUser } from '@/react-tools/test-mocks';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import { server } from '@/setup-tests/server';

import { LogView } from './LogView';

const id = '0123456789abcdef';

vi.mock('@uirouter/react', async (importOriginal: () => Promise<object>) => ({
  ...(await importOriginal()),
  useCurrentStateAndParams: () => ({
    params: { id, endpointId: '1', nodeName: 'worker-1' },
  }),
}));

vi.mock('@/portainer/services/notifications', () => ({
  notifyError: vi.fn(),
}));

let client: QueryClient;

afterEach(() => focusManager.setFocused(undefined));

function TestView() {
  // Use the production toast handler and retries, without the backoff delay.
  client = useQueryClient();
  client.getQueryCache().config.onError =
    queryClient.getQueryCache().config.onError;
  client.setDefaultOptions({ queries: { retry: 3, retryDelay: 0 } });
  return <LogView />;
}

function setup({
  inspect = 403,
  driver = 'json-file',
  logs = 200,
  listed = true,
  listError = false,
  listReady = Promise.resolve(),
} = {}) {
  // React Query logs rejected requests even for locally handled HTTP errors.
  // Match them by message, as React may print other warnings in between.
  const report = console.error;
  vi.spyOn(console, 'error').mockImplementation((error, ...rest) => {
    const message = String((error as Error)?.message ?? error);
    if (
      !/status code (403|404|500)|Unable to retrieve container/.test(message)
    ) {
      report(error, ...rest);
    }
  });
  vi.mocked(notifyError).mockClear();
  const inspections = vi.fn(() =>
    inspect === 200
      ? HttpResponse.json({
          Id: id,
          Name: '/inspected',
          HostConfig: { LogConfig: { Type: driver } },
        })
      : HttpResponse.json({ message: 'Inspect failed' }, { status: inspect })
  );
  const lists: Request[] = [];
  const logRequests = vi.fn(() =>
    logs === 200
      ? HttpResponse.json({
          lines: [
            {
              time: '2026-12-27T10:00:00.000000000Z',
              stream: 'stdout',
              match: false,
              text: 'service started',
            },
          ],
          matches: 1,
          found: 1,
          partial: false,
          more: false,
          scanned: 1,
        })
      : HttpResponse.json(
          {
            message:
              logs === 400
                ? 'Logging is disabled for this container'
                : 'Access to logs denied',
          },
          { status: logs }
        )
  );

  server.use(
    http.get(`/api/endpoints/1/docker/containers/${id}/json`, inspections),
    http.get('/api/endpoints/1/docker/containers/json', async ({ request }) => {
      lists.push(request);
      await listReady;
      if (listError) {
        return HttpResponse.json(
          { message: 'List unavailable' },
          { status: 500 }
        );
      }
      return HttpResponse.json(
        listed
          ? [
              {
                Id: id,
                Names: ['/from-list'],
                Labels: { 'com.docker.compose.project': 'demo' },
              },
            ]
          : []
      );
    }),
    http.get(`/api/docker/1/containers/${id}/logs`, logRequests),
    http.get('/api/stacks/log-mappings', () => HttpResponse.json({}))
  );

  const Component = withTestQueryProvider(
    withTestRouter(withUserProvider(TestView, createMockUser({ Role: 2 })), {
      stateConfig: [
        { name: 'portainer', abstract: true },
        { name: 'portainer.logMappings', url: '/mappings?search&containerId' },
      ],
    })
  );
  render(<Component />);
  return { inspections, lists, logRequests };
}

it('loads logs without retrying or notifying when inspect is forbidden', async () => {
  const list = Promise.withResolvers<void>();
  const { inspections, lists } = setup({ listReady: list.promise });
  try {
    expect(await screen.findByText('service started')).toBeVisible();
    expect(screen.getByText(id.slice(0, 12))).toBeVisible();
  } finally {
    list.resolve();
  }
  const name = await screen.findByText('from-list');
  expect(name).toBeVisible();
  expect(name.closest('a')).toBeNull();
  // The Compose label switches the link from a single container to stack mappings.
  const mapping = screen.getByText('Log export mappings');
  expect(mapping).toHaveAttribute(
    'href',
    expect.stringContaining(`search=${id}`)
  );
  expect(mapping.getAttribute('href')).not.toContain('containerId=');
  expect(inspections).toHaveBeenCalledTimes(1);
  expect(notifyError).not.toHaveBeenCalled();
  expect(lists).toHaveLength(1);
  expect(new URL(lists[0].url).searchParams.get('filters')).toBe(
    JSON.stringify({ id: [id] })
  );
  expect(lists[0].headers.get('X-PortainerAgent-Target')).toBe('worker-1');
});

it.each([false, true])(
  'uses the short ID without a container summary (list error: %s)',
  async (listError) => {
    setup({ listed: false, listError });
    expect(await screen.findByText('service started')).toBeVisible();
    expect(screen.getByText(id.slice(0, 12))).toBeVisible();
    expect(notifyError).not.toHaveBeenCalled();
  }
);

it.each([
  { logs: 400, message: 'Logging is disabled for this container' },
  { logs: 403, message: 'Access to logs denied' },
])(
  'shows the logs API error ($logs) when inspect is forbidden',
  async ({ logs, message }) => {
    setup({ logs });
    expect(await screen.findByRole('alert')).toHaveTextContent(message);
    expect(
      screen.queryByText('redeploy your container')
    ).not.toBeInTheDocument();
  }
);

it.each(['json-file', ''])(
  'keeps the details link and skips the list when inspect succeeds (driver: %s)',
  async (driver) => {
    const { lists } = setup({ inspect: 200, driver });
    expect(await screen.findByText('service started')).toBeVisible();
    expect(screen.getByText('inspected').closest('a')).not.toBeNull();
    expect(lists).toHaveLength(0);
  }
);

it('keeps the logs when a later inspect fails', async () => {
  setup({ inspect: 200 });
  expect(await screen.findByText('service started')).toBeVisible();
  server.use(
    http.get(`/api/endpoints/1/docker/containers/${id}/json`, () =>
      HttpResponse.json({ message: 'Agent unreachable' }, { status: 500 })
    )
  );

  // Coming back to the tab refreshes the container details.
  act(() => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });

  await waitFor(() =>
    expect(
      client
        .getQueryCache()
        .findAll()
        .map((query) => query.state.status)
    ).toContain('error')
  );
  // Let the view render the new status.
  await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
  expect(screen.getByText('service started')).toBeVisible();
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
});

it('shows the disabled panel for a known none driver', async () => {
  const { logRequests } = setup({ inspect: 200, driver: 'none' });
  expect(
    await screen.findByText(/Logging is disabled for this container/)
  ).toBeVisible();
  expect(logRequests).not.toHaveBeenCalled();
});

it.each([404, 500])(
  'shows an inspect error (%s) on the page',
  async (inspect) => {
    const { lists, logRequests } = setup({ inspect });
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Inspect failed'
    );
    expect(lists).toHaveLength(0);
    expect(logRequests).not.toHaveBeenCalled();
  }
);
