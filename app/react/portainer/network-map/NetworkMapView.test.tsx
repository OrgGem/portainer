import { fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';
import { afterEach } from 'vitest';

import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';

import { NetworkMapView } from './NetworkMapView';
import { inventory, linksLabel } from './graph';
import { MapPanel } from './MapPanel';

const local = { Id: 1, Name: 'Local', Type: 1 };
const agent = { Id: 2, Name: 'Remote', Type: 2 };
const bridge = { Id: 'bridge', Name: 'backend', Driver: 'bridge' };
const web = {
  Id: 'web',
  Names: ['/web'],
  State: 'running',
  NetworkSettings: {
    Networks: { backend: { NetworkID: 'bridge', IPAddress: '172.18.0.4' } },
  },
};
const pg = { Id: 'pg', Names: ['/postgres'], State: 'running' };

afterEach(() => {
  window.localStorage.clear();
});

function setup() {
  const calls: string[] = [];
  server.use(
    http.get('/api/endpoints', () =>
      HttpResponse.json([
        local,
        agent,
        { ...agent, Id: 3, Name: 'Edge', Type: 4 },
        { ...agent, Id: 4, Name: 'Podman', ContainerEngine: 'podman' },
      ])
    ),
    http.get('/api/endpoints/:id/docker/networks', ({ params }) => {
      calls.push(`${params.id}/networks`);
      return HttpResponse.json([bridge]);
    }),
    http.get(
      '/api/endpoints/:id/docker/containers/json',
      ({ params, request }) => {
        calls.push(
          `${params.id}/containers/${new URL(request.url).searchParams.get('all')}`
        );
        return HttpResponse.json(
          params.id === '1'
            ? [{ ...web, Labels: { [linksLabel]: '2/@container/postgres' } }]
            : [pg]
        );
      }
    )
  );
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(NetworkMapView))
  );
  render(<View />);
  return { user: userEvent.setup(), calls };
}

test('loads only the applied hosts, displays IP evidence and follows cross-environment links', async () => {
  const { user, calls } = setup();
  await user.click(
    await screen.findByRole('button', { name: 'Local container web' })
  );
  expect(screen.getByText('172.18.0.4')).toBeInTheDocument();
  expect(screen.queryByText(/Podman|Edge/)).toBeNull();
  await user.click(screen.getByRole('checkbox', { name: /Remote/ }));
  expect(calls.sort()).toEqual(['1/containers/true', '1/networks']);
  await user.click(screen.getByRole('button', { name: 'Apply selection' }));
  expect(
    await screen.findByRole('button', { name: 'Remote container postgres' })
  ).toBeInTheDocument();
  expect(calls).toHaveLength(6);
  await user.click(screen.getByLabelText('Cross-environment only'));
  expect(
    screen.queryByRole('button', { name: 'Local network backend' })
  ).toBeNull();
  await user.click(screen.getByRole('button', { name: 'List' }));
  const table = within(screen.getByRole('table'));
  expect(table.getByText('Docker label')).toBeInTheDocument();
  expect(table.getByText('Remote / postgres')).toBeInTheDocument();
  expect(table.getByText('Local / web')).toBeInTheDocument();
  expect(calls).toHaveLength(6);
});

test('an unavailable environment does not hide successful inventories and a refresh recovers it', async () => {
  const { user } = setup();
  await screen.findByRole('button', { name: 'Local container web' });
  server.use(
    http.get(
      '/api/endpoints/2/docker/networks',
      () => new HttpResponse(null, { status: 503 }),
      { once: true }
    )
  );
  await user.click(screen.getByRole('button', { name: 'Select all' }));
  await user.click(screen.getByRole('button', { name: 'Apply selection' }));
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Inventory unavailable for Remote'
  );
  expect(
    screen.getByRole('button', { name: 'Local container web' })
  ).toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: 'Refresh' }));
  expect(
    await screen.findByRole('button', { name: 'Remote container postgres' })
  ).toBeInTheDocument();
  expect(screen.queryByRole('alert')).toBeNull();
});

test('denies non-admins without loading the environment inventory', () => {
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(NetworkMapView)),
    {
      Id: 7,
      Role: 2,
      Username: 'test',
      EndpointAuthorizations: {},
      UseCache: false,
      ThemeSettings: { color: 'auto' },
    }
  );
  render(<View />);
  expect(
    screen.getByText('Administrator access required.')
  ).toBeInTheDocument();
});

test('allows local annotations, isolates them by user and removes them', async () => {
  const user = userEvent.setup();
  const data = [inventory(local, [bridge], [web]), inventory(agent, [], [pg])];
  function panel(userId: number) {
    return render(<MapPanel userId={userId} inventories={data} updated={0} />);
  }
  const first = panel(80);
  await user.click(screen.getByRole('button', { name: 'Manual links' }));
  await user.selectOptions(screen.getByLabelText('From'), '1/container/web');
  await user.selectOptions(screen.getByLabelText('To'), '2/container/pg');
  await user.type(screen.getByLabelText('Link name'), 'orders DB');
  await user.click(screen.getByRole('button', { name: 'Add link' }));
  expect(screen.getByText('orders DB')).toBeInTheDocument();
  first.unmount();
  const other = panel(81);
  await user.click(screen.getByLabelText('Cross-environment only'));
  expect(
    screen.getByText('No cross-environment links found')
  ).toBeInTheDocument();
  other.unmount();
  panel(80);
  await user.click(screen.getByLabelText('Cross-environment only'));
  expect(
    screen.getByRole('button', { name: 'Remote container postgres' })
  ).toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: 'Manual links' }));
  await user.click(screen.getByRole('button', { name: 'Remove orders DB' }));
  expect(
    screen.getByText('No cross-environment links found')
  ).toBeInTheDocument();
});

test('uses a bounded list for large snapshots and restores the graph when filtering', async () => {
  const user = userEvent.setup();
  const data = inventory(
    local,
    [],
    Array.from({ length: 180 }, (_, i) => ({ Id: `web-${i}` }))
  );
  render(<MapPanel inventories={[data]} userId={82} updated={0} />);
  expect(screen.getAllByRole('row')).toHaveLength(61);
  await user.type(screen.getByLabelText('Search map'), 'web-179');
  expect(
    screen.getByRole('button', { name: 'Local container web-179' })
  ).toBeInTheDocument();
});

test('switches between vertical and horizontal layouts and adjusts node/group spacing', async () => {
  const user = userEvent.setup();
  const c2 = {
    ...web,
    Id: 'api',
    Names: ['/api'],
  };
  const data = [inventory(local, [bridge], [web, c2])];
  render(<MapPanel inventories={data} userId={83} updated={0} />);

  const webBtn = screen.getByRole('button', { name: 'Local container web' });
  const apiBtn = screen.getByRole('button', { name: 'Local container api' });
  const netBtn = screen.getByRole('button', { name: 'Local network backend' });

  // Vertical default: web and api share the same column (left) with different top.
  expect(webBtn.style.left).toBe(apiBtn.style.left);
  expect(webBtn.style.top).not.toBe(apiBtn.style.top);

  // Switch to Horizontal: web and api share the same row (top) with different left.
  await user.click(screen.getByRole('button', { name: 'Horizontal' }));
  expect(
    screen.getByRole('button', { name: 'Horizontal' })
  ).toHaveAttribute('aria-pressed', 'true');
  expect(webBtn.style.top).toBe(apiBtn.style.top);
  expect(webBtn.style.left).not.toBe(apiBtn.style.left);

  // Increase Group gap: container row shifts further down from network row.
  const beforeGroupDelta =
    parseFloat(webBtn.style.top) - parseFloat(netBtn.style.top);
  const groupSlider = screen.getByLabelText('Group gap');
  fireEvent.change(groupSlider, { target: { value: '180' } });

  const afterGroupDelta =
    parseFloat(webBtn.style.top) - parseFloat(netBtn.style.top);
  expect(afterGroupDelta).toBeGreaterThan(beforeGroupDelta);

  // Reset restores default spacing cleanly.
  await user.click(screen.getByRole('button', { name: 'Reset spacing' }));
  expect(
    parseFloat(webBtn.style.top) - parseFloat(netBtn.style.top)
  ).toBe(beforeGroupDelta);
});

test('isolates layout preferences per user and keeps horizontal cross-lane trunks in outer gutter', async () => {
  const user = userEvent.setup();
  const data = [
    inventory(local, [bridge], [{ ...web, Labels: { [linksLabel]: '2/@container/postgres' } }]),
    inventory(agent, [], [pg]),
  ];
  const first = render(<MapPanel inventories={data} userId={90} updated={0} />);
  await user.click(screen.getByRole('button', { name: 'Horizontal' }));
  expect(screen.getByRole('button', { name: 'Horizontal' })).toHaveAttribute(
    'aria-pressed',
    'true'
  );
  // Cross-host horizontal mode reserves an outer left gutter so lane cards sit >= 44px from left edge.
  const webBtn = screen.getByRole('button', { name: 'Local container web' });
  expect(parseFloat(webBtn.style.left)).toBeGreaterThanOrEqual(44);
  first.unmount();

  // Another user still defaults to Vertical orientation.
  const second = render(<MapPanel inventories={data} userId={91} updated={0} />);
  expect(screen.getByRole('button', { name: 'Vertical' })).toHaveAttribute(
    'aria-pressed',
    'true'
  );
  second.unmount();
});
