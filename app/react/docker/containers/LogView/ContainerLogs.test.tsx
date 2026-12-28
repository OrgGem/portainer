import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { ContainerLogs } from './ContainerLogs';

function line(second: number, text: string, match = false) {
  return {
    time: `2026-12-27T10:00:0${second}.000000000Z`,
    stream: 'stdout',
    text,
    match,
  };
}

function setup() {
  const requests: Request[] = [];
  server.use(
    http.get('/api/docker/1/containers/abc/logs', ({ request }) => {
      requests.push(request);
      const query = new URL(request.url).searchParams;
      const keyword = query.get('keyword');
      return HttpResponse.json({
        lines: keyword
          ? [line(2, 'request timeout', true)]
          : [line(1, '\u001b[31mfirst\u001b[0m'), line(2, 'request timeout')],
        matches: keyword ? 1 : 2,
        found: keyword ? 4 : 2,
        scanned: keyword ? 900 : 2,
        more: !!keyword,
        partial: false,
      });
    })
  );

  const Component = withTestQueryProvider(ContainerLogs);
  render(
    <Component
      environmentId={1}
      containerId="abc"
      containerName="web"
      nodeName="worker-1"
    />
  );

  return { requests, user: userEvent.setup() };
}

it('shows the last lines of the container', async () => {
  const { requests } = setup();

  expect(await screen.findByText('request timeout')).toBeVisible();
  expect(screen.getByText('first')).toHaveStyle({ color: 'rgb(128, 0, 0)' });
  expect(requests[0].headers.get('X-PortainerAgent-Target')).toBe('worker-1');
  expect(new URL(requests[0].url).search).toBe('?limit=100');
});

it('searches on the server, marks the keyword and offers older lines', async () => {
  const { requests, user } = setup();
  await screen.findByText('request timeout');

  await user.type(screen.getByLabelText('Keyword'), 'TimeOut');
  await user.click(screen.getByRole('button', { name: 'Search' }));

  expect(await screen.findByText('timeout')).toHaveProperty('tagName', 'MARK');
  expect(
    screen.getByText(/1 of 4 matching lines shown, 900 lines searched/)
  ).toBeVisible();
  expect(
    screen.getByText('Auto-refresh is paused for this search.')
  ).toBeVisible();
  expect(new URL(requests[1].url).searchParams.get('keyword')).toBe('TimeOut');

  await user.click(screen.getByRole('button', { name: 'Show older lines' }));

  await waitFor(() => expect(requests).toHaveLength(3));
  expect(new URL(requests[2].url).searchParams.get('until')).toBe(
    '2026-12-27T10:00:01.999999999Z'
  );
  expect(
    await screen.findByRole('button', { name: 'Back to the first results' })
  ).toBeVisible();
});

it('shows why a search failed', async () => {
  // React Query reports a failed query on the console.
  vi.spyOn(console, 'error').mockImplementation(() => {});
  server.use(
    http.get('/api/docker/1/containers/abc/logs', () =>
      HttpResponse.json(
        { message: 'Other log searches are running. Try again shortly.' },
        { status: 429 }
      )
    )
  );
  const Component = withTestQueryProvider(ContainerLogs);
  render(<Component environmentId={1} containerId="abc" containerName="web" />);

  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Other log searches are running'
  );
  expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible();
});

it('searches a log with numeric levels', async () => {
  server.use(
    http.get('/api/docker/1/containers/abc/logs', () =>
      HttpResponse.json({
        lines: [line(1, '{"level":30,"msg":"hello"}', true)],
        matches: 1,
        found: 1,
        scanned: 1,
        more: false,
        partial: false,
      })
    )
  );
  const Component = withTestQueryProvider(ContainerLogs);
  render(<Component environmentId={1} containerId="abc" containerName="web" />);
  const user = userEvent.setup();

  await user.type(screen.getByLabelText('Keyword'), 'hello');
  await user.click(screen.getByRole('button', { name: 'Search' }));

  await waitFor(() =>
    expect(screen.getByTestId('container-log-output')).toContainHTML(
      '<mark>hello</mark>'
    )
  );
});
