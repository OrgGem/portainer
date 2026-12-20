import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { HttpResponse } from 'msw';
import { vi } from 'vitest';

import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';

import { NetworkMapView } from './NetworkMapView';
import { Diagram, DiagramBody } from './diagram';
import { diagramGraph, newDiagram } from './diagramGraph';
import { inventory } from './graph';

const params: { diagramId?: string } = {};
vi.mock('@uirouter/react', async (original: () => Promise<object>) => ({
  ...(await original()),
  useCurrentStateAndParams: () => ({ params }),
}));
vi.mock('@@/PageHeader', () => ({ PageHeader: () => null }));
vi.mock('@@/modals/confirm', () => ({
  confirmGenericDiscard: () => Promise.resolve(true),
  confirmDelete: () => Promise.resolve(true),
}));

const local = { Id: 1, Name: 'Local', Type: 1 };
const agent = { Id: 2, Name: 'Agent', Type: 2 };
const docker = {
  Id: 'abc',
  Names: ['/orders'],
  State: 'running',
  Image: 'private.example/orders:latest',
};
const body: DiagramBody = {
  ...newDiagram([1, 2]),
  name: 'Network lab',
  links: [
    {
      id: 'doc',
      from: '1/host',
      to: '2/container/abc',
      fromPort: '',
      toPort: '',
      label: 'Orders',
      kind: 'logical',
      vlan: 0,
    },
  ],
};
const diagram: Diagram = {
  body,
  id: 'lab',
  revision: 4,
  ownerId: 1,
  access: 'private',
  updatedAt: 1000,
};
const path = '/api/network-maps';
function button(name: string) {
  return screen.getByRole('button', { name });
}
function setup(doc?: Diagram, hosts = [local, agent]) {
  params.diagramId = doc?.id;
  const inventories: number[] = [];
  const list = vi.fn();
  server.use(
    http.get('/api/endpoints', () => HttpResponse.json(hosts)),
    http.get('/api/endpoints/:id/docker/networks', () => HttpResponse.json([])),
    http.get(
      '/api/endpoints/:id/docker/containers/json',
      ({ params: host }) => {
        inventories.push(Number(host.id));
        return HttpResponse.json([docker]);
      }
    ),
    http.get(path, () => {
      list();
      return HttpResponse.json([doc || diagram]);
    }),
    http.get(path + '/lab', () => HttpResponse.json(doc || diagram))
  );
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(NetworkMapView))
  );
  render(<View />);
  return { inventories, list };
}

test('keeps saved data separate from snapshots and never reattaches by name', () => {
  const live = inventory(
    agent,
    [],
    [docker, { Id: 'other', Names: ['/other'] }]
  );
  const graph = diagramGraph(
    body,
    [local, agent],
    [inventory(local, [], []), live]
  );
  expect(graph.visible.map((n) => n.key)).toEqual([
    '1/host',
    '2/host',
    '2/container/abc',
  ]);
  expect(graph.nodes.map((n) => n.key)).toContain('2/container/other');
  const replaced = diagramGraph(
    body,
    [local, agent],
    [inventory(agent, [], [{ ...docker, Id: 'new' }])]
  );
  expect(replaced.stale.map((n) => n.key)).toEqual([
    '1/host',
    '2/container/abc',
  ]);
  expect(JSON.stringify(replaced.visible)).not.toContain('orders');
});

test('loads diagrams only on demand and applies the selected diagram scope', async () => {
  const { inventories, list } = setup();
  fireEvent.click(
    await screen.findByRole('button', { name: 'Infrastructure' })
  );
  await screen.findByRole('option', { name: /Network lab/ });
  expect(list).toHaveBeenCalledTimes(1);
  expect(inventories).toEqual([1]);
  fireEvent.change(screen.getByLabelText('Open diagram'), {
    target: { value: 'lab' },
  });
  expect(await screen.findByDisplayValue('Network lab')).toBeVisible();
  expect(screen.getByRole('checkbox', { name: /Agent/ })).toBeChecked();
  expect(inventories.sort()).toEqual([1, 1, 2]);
});

test('a shared link opens in view-only mode on authorized environments', async () => {
  const { inventories } = setup({ ...diagram, ownerId: 9, access: 'view' });
  const name = await screen.findByDisplayValue('Network lab');
  expect(name).toBeDisabled();
  expect(inventories.sort()).toEqual([1, 2]);
  expect(screen.queryByRole('button', { name: 'Save' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Add device' })).toBeNull();
  fireEvent.click(button('Share'));
  expect(screen.queryByLabelText('Diagram access')).toBeNull();
  expect(screen.getByLabelText('Diagram link').getAttribute('value')).toContain(
    'diagramId=lab'
  );
});

test('a revoked environment blocks even the initial diagram inventory', async () => {
  const { inventories } = setup({
    ...diagram,
    body: { ...body, environmentIds: [1, 99] },
  });
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Diagram unavailable'
  );
  expect(inventories).toEqual([]);
  expect(screen.queryByDisplayValue('Network lab')).toBeNull();
});

test('a conflict preserves the draft for a private copy without Docker data', async () => {
  const posted = vi.fn();
  setup(diagram);
  server.use(
    http.put(path + '/lab', () => new HttpResponse(null, { status: 409 })),
    http.post(path, async ({ request }) => {
      const payload = await request.json();
      posted(payload);
      return HttpResponse.json({
        ...diagram,
        id: 'copy',
        revision: 1,
        body: { ...body, name: 'East (copy)' },
      });
    })
  );
  fireEvent.change(await screen.findByDisplayValue('Network lab'), {
    target: { value: 'East' },
  });
  fireEvent.click(button('Undo'));
  expect(screen.getByLabelText('Diagram name')).toHaveValue('Network lab');
  fireEvent.click(button('Redo'));
  fireEvent.click(button('Save'));
  expect(await screen.findByRole('alert')).toHaveTextContent(/newer revision/);
  expect(screen.getByLabelText('Diagram name')).toHaveValue('East');
  fireEvent.click(button('Save private copy'));
  await waitFor(() =>
    expect(posted).toHaveBeenCalledWith({
      revision: 0,
      access: 'private',
      body: { ...body, name: 'East (copy)' },
    })
  );
  expect(await screen.findByDisplayValue('East (copy)')).toBeVisible();
});

test('owner sharing saves the expected revision and exact references', async () => {
  const put = vi.fn();
  setup(diagram);
  server.use(
    http.put(path + '/lab', async ({ request }) => {
      put(await request.json());
      return HttpResponse.json({ ...diagram, revision: 5, access: 'edit' });
    })
  );
  fireEvent.click(await screen.findByRole('button', { name: 'Share' }));
  fireEvent.change(screen.getByLabelText('Diagram access'), {
    target: { value: 'edit' },
  });
  fireEvent.click(button('Update access'));
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith({ body, revision: 4, access: 'edit' })
  );
  expect(await screen.findByText(/Rev 5/)).toBeVisible();
});

test('keeps the diagram on an offline Agent but drops it on denied access', async () => {
  setup(diagram);
  let status = 503;
  server.use(
    http.get(
      '/api/endpoints/2/docker/networks',
      () => new HttpResponse(null, { status })
    )
  );
  expect(await screen.findByText(/Stale references/)).toBeVisible();
  expect(screen.getByDisplayValue('Network lab')).toBeVisible();
  expect(
    screen.queryByRole('button', { name: 'Docker container orders' })
  ).toBeNull();
  status = 403;
  fireEvent.click(button('Refresh'));
  await waitFor(() =>
    expect(screen.queryByDisplayValue('Network lab')).toBeNull()
  );
  expect(screen.queryByText(/Stale references/)).toBeNull();
});

test('rechecks a shared diagram when returning from another view', async () => {
  const { list } = setup({ ...diagram, ownerId: 7, access: 'view' });
  await screen.findByRole('option', { name: /Network lab/ });
  expect(list).toHaveBeenCalledTimes(1);
  fireEvent.click(button('List'));
  server.use(http.get(path, () => HttpResponse.json([])));
  fireEvent.click(button('Infrastructure'));
  expect(await screen.findByText(/Diagram unavailable/)).toBeVisible();
  expect(screen.queryByDisplayValue('Network lab')).toBeNull();
});

test('opening another tab keeps unsaved positions until explicitly discarded', async () => {
  setup(diagram);
  const host = await screen.findByRole('button', { name: 'Docker host Local' });
  fireEvent.keyDown(host, { key: 'ArrowRight', altKey: true });
  fireEvent.click(button('List'));
  fireEvent.click(button('Infrastructure'));
  expect(screen.getByText(/Unsaved/)).toBeVisible();
  fireEvent.click(button('Undo'));
  expect(screen.queryByText(/Unsaved/)).toBeNull();
});

test('access downgrade on save preserves collaborator draft for a private copy', async () => {
  const posted = vi.fn();
  const shared: Diagram = { ...diagram, ownerId: 9, access: 'edit' };
  let currentSummary: Diagram = shared;
  setup(shared);
  server.use(
    http.get(path, () => HttpResponse.json([currentSummary])),
    http.put(path + '/lab', () => {
      currentSummary = { ...shared, revision: 5, access: 'view' };
      return new HttpResponse(null, { status: 403 });
    }),
    http.post(path, async ({ request }) => {
      const payload = await request.json();
      posted(payload);
      return HttpResponse.json({
        ...diagram,
        id: 'copy',
        revision: 1,
        body: { ...body, name: 'Collaborator draft (copy)' },
      });
    })
  );
  fireEvent.change(await screen.findByDisplayValue('Network lab'), {
    target: { value: 'Collaborator draft' },
  });
  fireEvent.click(button('Save'));
  expect(await screen.findByRole('alert')).toHaveTextContent(
    /Edit access was removed/
  );
  expect(screen.getByLabelText('Diagram name')).toHaveValue(
    'Collaborator draft'
  );
  expect(screen.queryByRole('button', { name: 'Save' })).toBeNull();
  fireEvent.click(button('Save private copy'));
  await waitFor(() =>
    expect(posted).toHaveBeenCalledWith({
      revision: 0,
      access: 'private',
      body: { ...body, name: 'Collaborator draft (copy)' },
    })
  );
  expect(
    await screen.findByDisplayValue('Collaborator draft (copy)')
  ).toBeVisible();
});

test('owner can open, repair, and save an orphaned diagram after an environment is deleted', async () => {
  const put = vi.fn();
  const orphaned: Diagram = {
    ...diagram,
    ownerId: 1,
    body: { ...body, environmentIds: [1, 2] },
  };
  setup(undefined, [local]);
  server.use(
    http.get(path, () => HttpResponse.json([orphaned])),
    http.get(path + '/lab', () => HttpResponse.json(orphaned)),
    http.put(path + '/lab', async ({ request }) => {
      const payload = await request.json();
      put(payload);
      return HttpResponse.json({
        ...orphaned,
        revision: 5,
        body: { ...body, environmentIds: [1], links: [] },
      });
    })
  );
  fireEvent.click(
    await screen.findByRole('button', { name: 'Infrastructure' })
  );
  await screen.findByRole('option', { name: /Network lab/ });
  fireEvent.change(screen.getByLabelText('Open diagram'), {
    target: { value: 'lab' },
  });
  expect(await screen.findByDisplayValue('Network lab')).toBeVisible();
  expect(await screen.findByRole('alert')).toHaveTextContent(
    /Referenced environment\(s\) #2/
  );
  fireEvent.click(button('Update to active environments'));
  fireEvent.click(button('Save'));
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith({
      revision: 4,
      access: 'private',
      body: { ...body, environmentIds: [1], links: [] },
    })
  );
});
