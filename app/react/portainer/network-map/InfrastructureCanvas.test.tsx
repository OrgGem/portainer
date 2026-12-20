import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';

import type { Cable, DiagramNode, Selection } from './diagram';
import {
  InfrastructureCanvas,
  infrastructurePositions,
} from './InfrastructureCanvas';
import { cablePaths, cardSize } from './InfrastructureCanvasLayout';

const nodes: DiagramNode[] = [
  {
    key: 'device/core',
    kind: 'switch',
    name: 'Core',
    subtitle: '',
    device: {
      id: 'core',
      name: 'Core',
      kind: 'switch',
      parentId: '',
      note: '',
      ports: [
        { name: 'Trunk A', vlan: 10 },
        { name: 'Trunk B', vlan: 20 },
      ],
    },
  },
  { key: '2/host', kind: 'host', name: 'Secondary', subtitle: 'Agent' },
  { key: '1/host', kind: 'host', name: 'Primary', subtitle: 'Local' },
  {
    key: '1/network/n',
    kind: 'network',
    name: 'Missing',
    subtitle: 'No longer present',
    stale: true,
  },
];
const a: Cable = {
  id: 'a',
  kind: 'fiber',
  from: 'device/core',
  to: '1/host',
  fromPort: 'Trunk A',
  toPort: '',
  vlan: 10,
  label: 'Uplink',
};
const b: Cable = { ...a, id: 'b', to: '2/host', fromPort: 'Trunk B', vlan: 20 };
const links: Cable[] = [
  a,
  b,
  {
    ...a,
    id: 'c',
    from: '1/host',
    to: '2/host',
    fromPort: '',
    kind: 'logical',
    label: 'Peer',
  },
];

test('lays out a cycle once with distinct, ordered ports and orthogonal links', () => {
  const layout = infrastructurePositions(nodes, links, {});
  expect(Object.keys(layout)).toHaveLength(nodes.length);
  expect(layout['1/host'].x).toBeLessThan(layout['2/host'].x);
  const cards = nodes.map((node) => ({
    node,
    ...layout[node.key],
    ...cardSize(node),
  }));
  const paths = cablePaths(cards, links);
  expect(paths).toHaveLength(3);
  expect(paths[0].points[0].x).toBeLessThan(paths[1].points[0].x);
  paths.forEach(({ points }) => {
    points.slice(1).forEach((p, i) => {
      expect(p.x === points[i].x || p.y === points[i].y).toBe(true);
    });
  });
});

test('respects manual coordinates and moves automatic neighbors out of occupied slots', () => {
  const pin = infrastructurePositions(nodes, links, {})['1/host'];
  const layout = infrastructurePositions(nodes, links, { '2/host': pin });
  expect(layout['2/host']).toEqual(pin);
  expect(layout['1/host'].x).toBeGreaterThanOrEqual(
    pin.x + cardSize(nodes[1]).width
  );
});

function setup(readOnly: boolean, selection?: Selection) {
  const onSelect = vi.fn();
  const onMove = vi.fn();
  render(
    <InfrastructureCanvas
      nodes={nodes}
      links={links}
      positions={{ 'device/core': { x: 10, y: 20 } }}
      onMove={onMove}
      onSelect={onSelect}
      readOnly={readOnly}
      selection={selection}
    />
  );
  return {
    onSelect,
    onMove,
    user: userEvent.setup(),
    core: screen.getByRole('button', { name: 'Documented switch Core' }),
  };
}

test('exposes the exact endpoint, VLAN and stale source, including for a read-only viewer', async () => {
  const { user, onSelect, onMove, core } = setup(true, { cable: 'a' });
  expect(
    screen.getByRole('button', { name: 'Stale network Missing' })
  ).toBeVisible();
  expect(
    screen.getByRole('button', { name: 'Docker host Primary' })
  ).toBeVisible();
  expect(screen.getByText('Trunk A')).toBeVisible();
  const cable = screen.getByRole('button', {
    name: /Cable · fiber · Core \/ Trunk A · Primary · Uplink · VLAN 10/,
  });
  expect(cable).toHaveAttribute('aria-pressed', 'true');
  fireEvent.keyDown(cable, { key: 'Enter' });
  expect(onSelect).toHaveBeenCalledWith(undefined);
  await user.click(core);
  expect(onSelect).toHaveBeenCalledWith({ node: 'device/core' });
  fireEvent.keyDown(core, { key: 'ArrowDown', altKey: true });
  expect(onMove).not.toHaveBeenCalled();
});

test('emits a single bounded change for each keyboard or drag gesture and ignores pan', async () => {
  const { user, onMove, onSelect, core } = setup(false);
  fireEvent.keyDown(core, { key: 'ArrowLeft', altKey: true });
  expect(onMove).toHaveBeenCalledWith('device/core', { x: 0, y: 20 });
  await user.pointer([
    { keys: '[MouseLeft>]', target: core, coords: { x: 20, y: 10 } },
    { coords: { x: 100, y: 30 } },
    { keys: '[/MouseLeft]' },
  ]);
  expect(onMove).toHaveBeenCalledTimes(2);
  expect(onMove.mock.calls[1][1].x).toBeGreaterThan(10);
  expect(Number.isInteger(onMove.mock.calls[1][1].y)).toBe(true);
  expect(onSelect).not.toHaveBeenCalled();
  const background = screen.getByRole('group', {
    name: 'Infrastructure diagram',
  });
  await user.pointer([
    { keys: '[MouseLeft>]', target: background, coords: { x: 5, y: 5 } },
    { coords: { x: 50, y: 50 } },
    { keys: '[/MouseLeft]' },
  ]);
  expect(onMove).toHaveBeenCalledTimes(2);
  await user.click(screen.getByRole('button', { name: /Cable · logical/ }));
  expect(onSelect).toHaveBeenCalledWith({ cable: 'c' });
});
