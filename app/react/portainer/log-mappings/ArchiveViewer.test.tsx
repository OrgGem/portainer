import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { vi } from 'vitest';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';

import { LogMappingsView } from './LogMappingsView';
import { ArchiveViewer } from './ArchiveViewer';
import type { Row } from './format';

vi.mock('@@/PageHeader', () => ({ PageHeader: () => <div>Archive test</div> }));
const fields = {
  Time: true,
  ContainerID: true,
  ContainerName: true,
  Stream: true,
};
const id = '1'.repeat(64);
const row: Row = {
  ID: 'rule',
  SourceID: 'stack/1/98',
  Name: 'orders',
  StackID: 1,
  Version: 2,
  Environment: { ID: 1, Name: 'Lab' },
  Containers: [
    { ID: id, Name: 'orders-api-1', Service: 'api' },
    { ID: 'b'.repeat(64), Name: 'orders-db-1', Service: 'db' },
  ],
  ConfigVersion: 8,
  Enabled: true,
  Status: 'Enabled',
  Kind: 'Host',
  Destination: 'archive',
  Path: 'log',
  Service: '',
  Codec: 'JSONL',
  TemplateID: 'container-archive',
  ArchiveVersions: [
    { Version: 2, Service: '', Codec: 'JSONL', Fields: fields },
    {
      Version: 1,
      Service: 'api',
      Codec: 'CSV',
      Fields: {
        Time: false,
        ContainerID: false,
        ContainerName: false,
        Stream: false,
      },
    },
  ],
};
const page = {
  Fields: fields,
  Entries: [
    {
      Timestamp: '2024-01-16T11:00:00Z',
      Line: 'unique result',
      ContainerID: id,
      ContainerName: 'orders-api-1',
      Stream: 'stderr',
    },
  ],
  Matched: 1,
  Skipped: 0,
  Scanned: 3,
  Files: 1,
  Truncated: false,
  Partial: false,
};
function setup() {
  const queries: Record<string, unknown>[] = [];
  server.use(
    http.post('/api/stacks/log-mappings/archive', async ({ request }) => {
      const url = new URL(request.url);
      expect(url.search).toBe('?environmentId=1');
      queries.push((await request.json()) as Record<string, unknown>);
      return HttpResponse.json(page);
    })
  );
  render(<ArchiveViewer row={row} initialContainer={id} onClose={vi.fn()} />);
  return { queries, user: userEvent.setup() };
}

test('searches only on submit with local dates converted to an exact UTC interval and the full Docker ID', async () => {
  const { user, queries } = setup();
  expect(screen.getByLabelText('Container')).toHaveValue(id);
  expect(screen.queryByText(/orders-db-1/)).toBeNull();
  await user.selectOptions(screen.getByLabelText('Stream'), 'stderr');
  await user.type(screen.getByLabelText('Search archived text'), 'unique');
  const from = '2024-01-16T11:00:00';
  const until = '2024-01-16T12:00:00';
  fireEvent.change(screen.getByLabelText('From'), { target: { value: from } });
  fireEvent.change(screen.getByLabelText('Until (exclusive)'), {
    target: { value: until },
  });
  expect(queries).toHaveLength(0);
  await user.click(screen.getByRole('button', { name: 'Search logs' }));
  expect(await screen.findByLabelText('Archived log lines')).toHaveTextContent(
    'unique result'
  );
  expect(queries).toEqual([
    {
      RuleID: 'rule',
      RuleVersion: 2,
      Service: 'api',
      From: new Date(from).toISOString(),
      Until: new Date(until).toISOString(),
      ContainerID: id,
      ContainerName: '',
      Stream: 'stderr',
      Search: 'unique',
      Limit: 200,
    },
  ]);
  await user.click(screen.getByText('Yesterday'));
  expect(screen.queryByLabelText('Archived log lines')).toBeNull();
  expect(queries).toHaveLength(1);
});

test('shows the coverage of an older mapping and clears incompatible filters', async () => {
  const { user, queries } = setup();
  await user.selectOptions(screen.getByLabelText('Rule version'), '1');
  expect(screen.getByText(/Service-wide results/)).toBeVisible();
  expect(screen.getByText(/No Docker timestamp/)).toBeVisible();
  expect(screen.queryByLabelText('Container')).toBeNull();
  expect(screen.queryByLabelText('Stream')).toBeNull();
  await user.click(screen.getByText('Search logs'));
  await waitFor(() =>
    expect(queries[0]).toMatchObject({
      RuleVersion: 1,
      ContainerID: '',
      Service: 'api',
      Stream: '',
    })
  );
});

test('allows a removed container, enforces the time range and invalidates the replica on service change', async () => {
  const { user, queries } = setup();
  await user.selectOptions(screen.getByLabelText('Container'), 'manual');
  const submit = screen.getByText('Search logs');
  expect(submit).toBeDisabled();
  fireEvent.change(screen.getByLabelText('Archived container ID'), {
    target: { value: 'a'.repeat(64) },
  });
  expect(submit).toBeEnabled();
  fireEvent.change(screen.getByLabelText('From'), {
    target: { value: '2001-01-01T11:00:00' },
  });
  expect(submit).toBeDisabled();
  await user.click(screen.getByText('Last 6 hours'));
  await user.click(submit);
  await waitFor(() =>
    expect(queries[0]).toMatchObject({ ContainerID: 'a'.repeat(64) })
  );
  await screen.findByLabelText('Archived log lines');
  fireEvent.change(screen.getByLabelText('Service'), {
    target: { value: 'db' },
  });
  expect(screen.getByLabelText('Container')).toHaveValue('');
});

test.each([false, true])(
  'requires global archive permissions on inventory, global=%s',
  async (Global) => {
    server.use(
      http.get('/api/stacks/log-mappings', () =>
        HttpResponse.json({
          Global,
          Items: [row],
          Total: 1,
          ContainerCount: 2,
          Environments: [row.Environment],
          Templates: [],
        })
      )
    );
    const Component = withTestQueryProvider(withTestRouter(LogMappingsView));
    render(<Component />);
    const user = userEvent.setup();
    await screen.findByText('orders');
    expect(!!screen.queryByText('View logs')).toBe(Global);
    if (!Global) return;
    await user.click(screen.getByText('View logs'));
    expect(screen.getByText('Search logs')).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Log mappings' }));
    expect(screen.getByText('View logs')).toBeVisible();
  }
);

test('offers historical replicas absent from Docker and only reuses them for that service', async () => {
  const { user } = setup();
  const past = 'e'.repeat(64);
  const ids: string[] = [];
  server.use(
    http.post('/api/stacks/log-mappings/archive', async ({ request }) => {
      const body = (await request.json()) as { ContainerID: string };
      ids.push(body.ContainerID);
      return HttpResponse.json({
        ...page,
        Entries: [
          {
            ...page.Entries[0],
            ContainerID: past,
            ContainerName: 'api-removed',
          },
        ],
      });
    })
  );
  const containers = screen.getByLabelText('Container');
  await user.selectOptions(containers, '');
  await user.click(screen.getByText('Search logs'));
  await user.selectOptions(
    containers,
    await screen.findByRole('option', { name: /api-removed/ })
  );
  await user.click(screen.getByText('Search logs'));
  await screen.findByLabelText('Archived log lines');
  expect(ids).toEqual(['', past]);
  fireEvent.change(screen.getByLabelText('Service'), {
    target: { value: 'db' },
  });
  expect(screen.queryByRole('option', { name: /api-removed/ })).toBeNull();
});
