import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { vi } from 'vitest';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';

import { ElasticsearchPanel } from './ElasticsearchPanel';
import { LogMappingsView } from './LogMappingsView';

vi.mock('@@/PageHeader', () => ({ PageHeader: () => <h1>Log mappings</h1> }));
vi.mock('@/portainer/services/notifications', () => ({
  notifySuccess: vi.fn(),
}));

const url = '/api/stacks/log-mappings/elasticsearch';
const environments = [
  { ID: 1, Name: 'Local' },
  { ID: 2, Name: 'Agent' },
];
const empty = {
  Managed: true,
  Active: false,
  Locked: false,
  Configured: false,
  Name: '',
  Endpoint: '',
  IndexPrefix: '',
  APIKey: false,
  Version: 1,
};
const saved = {
  ...empty,
  Name: 'Orders',
  Endpoint: 'https://es.example.org:9200',
  IndexPrefix: 'orders',
  Configured: true,
  APIKey: true,
  Version: 2,
};

function setup() {
  const Panel = withTestQueryProvider(() => (
    <ElasticsearchPanel environments={environments} initial="2" />
  ));
  render(<Panel />);
  return userEvent.setup();
}

function button(name: string) {
  return screen.getByRole('button', { name });
}

test('sets up a managed Agent, then tests only the saved version and keeps the encoded key write-only', async () => {
  const writes: unknown[] = [];
  const checks: unknown[] = [];
  server.use(
    http.get(url, () => HttpResponse.json(empty)),
    http.put(url, async ({ request }) => {
      writes.push([
        new URL(request.url).searchParams.get('environmentId'),
        await request.json(),
      ]);
      return HttpResponse.json(saved);
    }),
    http.post(url, async ({ request }) => {
      checks.push([
        new URL(request.url).searchParams.get('environmentId'),
        await request.json(),
      ]);
      return HttpResponse.json({ OK: true });
    })
  );
  const user = setup();
  await user.type(await screen.findByLabelText('Connection name'), 'Orders');
  const endpoint = screen.getByLabelText('Elasticsearch endpoint');
  await user.type(endpoint, 'http://es.example.org');
  await user.type(screen.getByLabelText('Index prefix'), 'orders');
  expect(screen.getByText('orders-env-2-YYYY.MM.DD')).toBeVisible();
  expect(screen.getByText(/Enter an HTTPS address/)).toBeVisible();
  await user.type(screen.getByLabelText('Encoded API key'), 'will-clear');
  expect(button('Save connection')).toBeDisabled();
  await user.clear(endpoint);
  await user.type(endpoint, saved.Endpoint + '/');
  expect(screen.getByLabelText('Encoded API key')).toHaveValue('');
  expect(button('Save connection')).toBeDisabled();
  await user.type(screen.getByLabelText('Encoded API key'), 'ZXNhOi0=');
  await user.click(button('Save connection'));
  expect(await screen.findByText(/connection saved/)).toBeVisible();
  expect(writes).toEqual([
    [
      '2',
      {
        Version: 1,
        Name: saved.Name,
        Endpoint: saved.Endpoint,
        IndexPrefix: saved.IndexPrefix,
        APIKey: true,
        Key: 'ZXNhOi0=',
      },
    ],
  ]);
  expect(screen.getByLabelText('Encoded API key')).toHaveValue('');
  expect(button('Save connection')).toBeDisabled();
  expect(checks).toHaveLength(0);
  await user.click(button('Test connection'));
  expect(await screen.findByText(/Vector reached/)).toBeVisible();
  expect(checks).toEqual([['2', { Version: 2 }]]);
  await user.type(screen.getByLabelText('Index prefix'), '-prod');
  expect(button('Test connection')).toBeDisabled();
  expect(screen.queryByText(/Vector reached/)).toBeNull();
  expect(button('Save connection')).toBeEnabled();
  await user.type(screen.getByLabelText('Elasticsearch endpoint'), '/gateway');
  expect(button('Save connection')).toBeDisabled();
});

test('resets connection drafts between environments and removes a saved connection only after confirmation', async () => {
  const writes: unknown[] = [];
  server.use(
    http.get(url, ({ request }) =>
      HttpResponse.json(
        new URL(request.url).searchParams.get('environmentId') === '2'
          ? saved
          : empty
      )
    ),
    http.put(url, async ({ request }) => {
      writes.push([
        new URL(request.url).searchParams.get('environmentId'),
        await request.json(),
      ]);
      return HttpResponse.json({ ...empty, Version: 3 });
    })
  );
  const user = setup();
  await user.type(await screen.findByLabelText('Encoded API key'), 'unsaved');
  const env = screen.getByLabelText('Environment for Elasticsearch');
  await user.selectOptions(env, '1');
  expect(await screen.findByLabelText('Encoded API key')).toHaveValue('');
  expect(screen.getByLabelText('Elasticsearch endpoint')).toHaveValue('');
  await user.selectOptions(env, '2');
  await user.click(
    await screen.findByRole('button', { name: 'Remove connection' })
  );
  await user.click(button('Cancel'));
  expect(writes).toHaveLength(0);
  await user.click(button('Remove connection'));
  await user.click(button('Confirm removal'));
  expect(await screen.findByText(/connection removed/)).toBeVisible();
  expect(writes).toEqual([['2', { Version: 2, Remove: true }]]);
});

test('gateway mode omits the key on save and surfaces a conflict', async () => {
  const writes: unknown[] = [];
  server.use(
    http.get(url, () => HttpResponse.json(saved)),
    http.put(url, async ({ request }) => {
      writes.push(await request.json());
      return HttpResponse.json(
        { message: 'Configuration changed' },
        { status: 409 }
      );
    })
  );
  const user = setup();
  await user.type(await screen.findByLabelText('Encoded API key'), 'discarded');
  await user.selectOptions(screen.getByLabelText('Authentication'), 'gateway');
  expect(screen.queryByLabelText('Encoded API key')).toBeNull();
  const errors = vi.spyOn(console, 'error').mockImplementation(() => {});
  try {
    await user.click(button('Save connection'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Configuration changed'
    );
    expect(JSON.stringify(errors.mock.calls)).not.toContain('discarded');
  } finally {
    errors.mockRestore();
  }
  expect(writes).toEqual([
    {
      Version: 2,
      Name: saved.Name,
      Endpoint: saved.Endpoint,
      IndexPrefix: saved.IndexPrefix,
      APIKey: false,
    },
  ]);
});

test.each([{ Active: true }, { Locked: true }])(
  'keeps configured connections read-only while active or managed by Portainer Server %o',
  async (state) => {
    server.use(
      http.get(url, () => HttpResponse.json({ ...saved, ...state })),
      http.post(url, () => HttpResponse.json({ OK: false }))
    );
    const user = setup();
    expect(
      await screen.findByLabelText('Elasticsearch endpoint')
    ).toBeDisabled();
    expect(screen.queryByText('Save connection')).toBeNull();
    expect(screen.queryByText('Remove connection')).toBeNull();
    await user.click(button('Test connection'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'could not verify'
    );
  }
);

test.each([true, false])(
  'exposes the connection panel only to a global admin (%s) and only loads it on demand',
  async (global) => {
    const reads: string[] = [];
    server.use(
      http.get('/api/stacks/log-mappings', () =>
        HttpResponse.json({
          Global: global,
          Environments: environments,
          Items: [],
          Total: 0,
          ContainerCount: 0,
          Templates: [],
        })
      ),
      http.get(url, ({ request }) => {
        reads.push(request.url);
        return HttpResponse.json({ ...empty, Managed: false });
      })
    );
    const Page = withTestQueryProvider(withTestRouter(LogMappingsView));
    render(<Page />);
    const user = userEvent.setup();
    await screen.findByRole('option', { name: 'Agent' });
    expect(reads).toHaveLength(0);
    const action = screen.queryByRole('button', { name: 'Elasticsearch' });
    expect(!!action).toBe(global);
    if (!global) return;
    await user.click(button('Elasticsearch'));
    expect(await screen.findByText(/Install managed Vector/)).toBeVisible();
    expect(screen.queryByText('Save connection')).toBeNull();
    expect(reads).toHaveLength(1);
    await user.click(screen.getByRole('button', { name: /Templates ·/ }));
    await waitFor(() =>
      expect(screen.queryByLabelText('Elasticsearch connection')).toBeNull()
    );
  }
);
