import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';

import { withTestRouter } from '@/react/test-utils/withRouter';

import { inventory, linksLabel } from './graph';
import { projectTopology } from './topology';
import { TopologyDetails, TopologyInventory } from './TopologyDetails';

const host = { Id: 3, Name: 'Remote', Type: 2 };
const bridge = {
  Id: 'network-1',
  Name: 'checkout',
  Driver: 'bridge',
  Scope: 'local',
  Internal: false,
  IPAM: { Config: [{ Subnet: '172.18.0.0/24', Gateway: '172.18.0.1' }] },
};

function replica(index: number) {
  return {
    Id: 'container-' + index,
    Names: ['/api-' + index],
    Image: 'org/shop:v2',
    State: 'running',
    Labels: {
      'com.docker.compose.service': 'api',
      'com.docker.compose.project': 'shop',
      ...(index === 1 ? { [linksLabel]: '3/@container/db' } : {}),
    },
    Ports: [
      {
        IP: '127.0.0.1',
        PublicPort: 8000 + index,
        PrivatePort: 8080,
        Type: 'tcp' as const,
      },
      { PrivatePort: 9999, Type: 'udp' as const },
    ],
    NetworkSettings: {
      Networks: {
        checkout: {
          NetworkID: bridge.Id,
          IPAddress: '172.18.0.' + (index + 1),
        },
      },
    },
  };
}
const sample = inventory(
  host,
  [bridge],
  [replica(1), replica(2), { Id: 'database', Names: ['/db'] }]
);
test('shows partial service dependencies, member IP evidence and replica navigation', async () => {
  const Inspector = withTestRouter(TopologyDetails);
  const user = userEvent.setup();
  const { nodes, edges } = projectTopology([sample], [], 'stacks');
  const selected = nodes.find((n) => n.members)!;
  const onReplica = vi.fn();
  const onSelect = vi.fn();
  const onClose = vi.fn();
  render(
    <Inspector
      selected={selected}
      edges={edges}
      onSelect={onSelect}
      onReplica={onReplica}
      onClose={onClose}
    />
  );
  expect(screen.getByText('2 of 2 running')).toBeVisible();
  expect(screen.getByText('1 of 2 source replicas')).toBeVisible();
  expect(screen.getByText(linksLabel)).toBeVisible();
  expect(screen.queryByText('Open container')).not.toBeInTheDocument();
  await user.click(screen.getByText('Evidence (2)'));
  expect(screen.getByText('172.18.0.2')).toBeVisible();
  expect(screen.getByText('172.18.0.3')).toBeVisible();
  await user.click(screen.getByRole('button', { name: /api-2 running/ }));
  expect(onReplica).toHaveBeenCalledWith(selected.members?.[1]);
  await user.click(screen.getByRole('button', { name: /Remote \/ db/ }));
  expect(onSelect).toHaveBeenCalledWith(nodes.find((n) => n.name === 'db'));
  await user.click(screen.getByRole('button', { name: 'Close details' }));
  expect(onClose).toHaveBeenCalledOnce();
});

test('keeps host binds distinct from container-only ports and shows scoped IPAM', () => {
  const Inspector = withTestRouter(TopologyDetails);
  const { nodes, edges } = projectTopology([sample], [], 'networks');
  const props = {
    edges,
    onSelect: vi.fn(),
    onReplica: vi.fn(),
    onClose: vi.fn(),
  };
  const { rerender } = render(
    <Inspector
      {...props}
      selected={nodes.find((n) => n.id === 'container-1')!}
    />
  );
  expect(screen.getByText('127.0.0.1:8001 → 8080/tcp')).toBeVisible();
  expect(screen.getByText('9999/udp · unpublished')).toBeVisible();
  expect(screen.getByText('172.18.0.2')).toBeVisible();
  expect(screen.getByText('Open container')).toBeVisible();
  rerender(
    <Inspector {...props} selected={nodes.find((n) => n.id === bridge.Id)!} />
  );
  expect(screen.getByText('172.18.0.1')).toBeVisible();
  expect(screen.getByText('172.18.0.0/24')).toBeVisible();
  expect(screen.getByText('Open network')).toBeVisible();
});

test('sorts, pages and navigates actual resources in the inventory', async () => {
  const user = userEvent.setup();
  const data = inventory(
    host,
    [bridge],
    Array.from({ length: 30 }, (_, i) => replica(i + 1))
  );
  const { nodes, edges } = projectTopology([data], [], 'networks');
  const onSelect = vi.fn();
  const { rerender } = render(
    <TopologyInventory nodes={nodes} edges={edges} onSelect={onSelect} />
  );
  const table = within(
    screen.getByRole('table', { name: 'Resource inventory' })
  );
  expect(table.getAllByRole('row')).toHaveLength(26);
  expect(table.getByText('checkout · 172.18.0.2')).toBeVisible();
  await user.click(screen.getByRole('button', { name: 'Next' }));
  expect(table.getAllByRole('row')).toHaveLength(7);
  expect(screen.getByRole('button', { name: 'Next' })).toBeDisabled();
  await user.click(table.getByRole('button', { name: 'Resource' }));
  expect(table.getByRole('columnheader', { name: 'Resource' })).toHaveAttribute(
    'aria-sort',
    'descending'
  );
  const row = within(table.getAllByRole('row')[1]);
  await user.click(row.getByRole('button', { name: 'checkout' }));
  expect(onSelect).toHaveBeenCalledWith(nodes.find((n) => n.id === bridge.Id));
  await user.click(screen.getByRole('button', { name: 'Next' }));
  rerender(
    <TopologyInventory
      nodes={nodes.slice(0, 2)}
      edges={edges}
      onSelect={onSelect}
    />
  );
  expect(table.getAllByRole('row')).toHaveLength(3);
});

test('lists each target replica once when only service-level references are visible', () => {
  const { nodes } = projectTopology([sample], [], 'stacks');
  const hub = nodes.find((n) => n.members)!;
  const replica = hub.members![0];
  render(
    <TopologyInventory nodes={[hub, replica]} edges={[]} onSelect={vi.fn()} />
  );
  expect(screen.getAllByRole('row')).toHaveLength(3);
  expect(screen.getByRole('button', { name: 'api-1' })).toBeVisible();
  expect(screen.getByRole('button', { name: 'api-2' })).toBeVisible();
});
