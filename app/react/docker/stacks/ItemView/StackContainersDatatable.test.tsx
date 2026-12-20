import { QueryClient } from '@tanstack/react-query';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { queryKeys } from '@/react/docker/containers/queries/query-keys';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import { createMockEnvironment } from '@/react-tools/test-mocks';
import { withReactQuery } from '@/react-tools/withReactQuery';
import { server } from '@/setup-tests/server';

import { StackContainersDatatable } from './StackContainersDatatable';

vi.mock('@uirouter/react', async (importOriginal: () => Promise<object>) => ({
  ...(await importOriginal()),
  useCurrentStateAndParams: () => ({ params: { endpointId: 1 } }),
}));

// Keep the real selection column and bulk actions, excluding unrelated
// per-container resource polling and the quick action menus.
vi.mock(
  '@/react/docker/containers/ListView/ContainersDatatable/columns',
  () => ({
    useColumns: () => [{ id: 'name', header: 'Name', accessorKey: 'Names.0' }],
  })
);

function container(id: string, name: string, volume: string) {
  return {
    Id: id,
    Names: [`/${name}`],
    Labels: { 'com.docker.compose.project': 'orders' },
    State: 'running',
    Status: 'Up 2 minutes',
    Mounts: [
      {
        Type: 'volume',
        Name: volume,
        Driver: 'local',
        Destination: '/data',
        RW: true,
      },
    ],
  };
}

const api = container('a'.repeat(64), 'orders-api', 'uploads');
const db = container('b'.repeat(64), 'orders-db', 'pgdata');
const worker = container('c'.repeat(64), 'orders-worker', 'jobs');

async function renderStack() {
  const user = userEvent.setup();
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  let containers = [api, db, worker];
  const requests: URL[] = [];
  server.use(
    http.get('/api/endpoints/1', () =>
      HttpResponse.json(createMockEnvironment({ Id: 1 }))
    ),
    http.get('/api/endpoints/1/docker/info', () => HttpResponse.json({})),
    http.get('/api/endpoints/1/docker/containers/json', ({ request }) => {
      requests.push(new URL(request.url));
      return HttpResponse.json(containers);
    })
  );

  const Wrapped = withReactQuery(
    withUserProvider(withTestRouter(StackContainersDatatable)),
    client
  );
  render(<Wrapped stackName="orders" />);
  await screen.findByText('uploads');

  return {
    user,
    requests,
    async refresh(next: typeof containers) {
      containers = next;
      await client.invalidateQueries(queryKeys.list(1));
    },
  };
}

function checkbox({ Id }: typeof api) {
  return screen.getByTestId(`select-row-checkbox_${Id}`);
}

function volumes() {
  return within(screen.getByRole('table', { name: 'Related volumes table' }));
}

test('shows the union of volumes for checked stack containers and restores all when unchecked', async () => {
  const { user, requests } = await renderStack();
  expect(volumes().getByText('pgdata')).toBeVisible();
  expect(volumes().getByText('jobs')).toBeVisible();
  await user.click(checkbox(api));
  expect(volumes().getByText('uploads')).toBeVisible();
  expect(volumes().queryByText('pgdata')).not.toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Stop' })).toBeEnabled();
  await user.click(checkbox(db));
  expect(volumes().getByText('pgdata')).toBeVisible();
  expect(volumes().getByText('uploads')).toBeVisible();
  expect(volumes().queryByText('jobs')).not.toBeInTheDocument();
  await user.click(checkbox(api));
  expect(volumes().queryByText('uploads')).not.toBeInTheDocument();
  await user.click(checkbox(db));
  expect(volumes().getByText('jobs')).toBeVisible();
  expect(screen.getByRole('button', { name: 'Stop' })).toBeDisabled();

  expect(requests).toHaveLength(1);
  expect(JSON.parse(requests[0].searchParams.get('filters') || '{}')).toEqual({
    label: ['com.docker.compose.project=orders'],
  });
});

test('filtering the volume panel does not select containers for bulk actions', async () => {
  const { user, requests } = await renderStack();
  const filter = screen.getByRole('combobox', {
    name: 'Filter volumes by container',
  });
  await user.selectOptions(filter, db.Id);
  expect(volumes().getByText('pgdata')).toBeVisible();
  expect(volumes().queryByText('uploads')).not.toBeInTheDocument();
  expect(checkbox(db)).not.toBeChecked();
  expect(screen.getByRole('button', { name: 'Stop' })).toBeDisabled();

  await user.click(checkbox(api));
  expect(filter).toHaveValue(api.Id);
  expect(volumes().queryByText('pgdata')).not.toBeInTheDocument();
  await user.selectOptions(filter, '');
  expect(volumes().getByText('pgdata')).toBeVisible();
  expect(checkbox(api)).toBeChecked();
  expect(checkbox(db)).not.toBeChecked();
  expect(requests).toHaveLength(1);
});

test('tracks the selected Docker ID across refreshes and clears selection when the container is recreated', async () => {
  const { user, refresh } = await renderStack();
  await user.click(checkbox(api));
  await refresh([db, container(api.Id, 'orders-api', 'new-uploads')]);
  expect(await screen.findByText('new-uploads')).toBeVisible();
  expect(checkbox(api)).toBeChecked();
  expect(volumes().queryByText('pgdata')).not.toBeInTheDocument();
  const replacement = container(
    'd'.repeat(64),
    'orders-api',
    'recreated-uploads'
  );
  await refresh([db, replacement]);
  expect(await screen.findByText('recreated-uploads')).toBeVisible();
  expect(volumes().getByText('pgdata')).toBeVisible();
  expect(checkbox(replacement)).not.toBeChecked();
  expect(screen.getByRole('button', { name: 'Stop' })).toBeDisabled();
});
