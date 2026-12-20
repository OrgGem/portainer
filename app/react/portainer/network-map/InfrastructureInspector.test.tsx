import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';

import { DiagramBody, DiagramNode, Selection } from './diagram';
import { InfrastructureInspector } from './InfrastructureInspector';

const body: DiagramBody = {
  version: 1,
  name: 'Edge',
  environmentIds: [1],
  devices: [
    { id: 'dc', kind: 'site', name: 'Lab', parentId: '', ports: [], note: '' },
    {
      id: 'r1',
      kind: 'rack',
      name: 'West',
      parentId: 'dc',
      ports: [],
      note: '',
    },
    {
      id: 'sw',
      kind: 'switch',
      name: 'Core',
      parentId: 'r1',
      ports: [
        { name: 'eth0', vlan: 42 },
        { name: 'eth1', vlan: 0 },
      ],
      note: 'Spare on shelf',
    },
  ],
  links: [
    {
      id: 'up',
      kind: 'fiber',
      from: 'device/sw',
      fromPort: 'eth0',
      to: '1/host',
      toPort: '',
      label: 'Uplink',
      vlan: 42,
    },
    {
      id: 'app',
      kind: 'logical',
      from: '1/container/missing',
      fromPort: '',
      to: 'device/sw',
      toPort: 'eth0',
      label: 'App',
      vlan: 0,
    },
  ],
  positions: {
    'device/sw': { x: 10, y: 15 },
    '1/host': { x: 14, y: 2 },
    '1/container/missing': { x: 18, y: 2 },
  },
};
const nodes: DiagramNode[] = [
  ...body.devices.map((device) => ({
    key: `device/${device.id}`,
    name: device.name,
    kind: device.kind,
    device,
    subtitle: 'Documented',
  })),
  { key: '1/host', kind: 'host', name: 'Docker', subtitle: 'Local' },
  {
    key: '1/container/missing',
    kind: 'container',
    name: 'Missing container',
    subtitle: 'Local',
    stale: true,
  },
  {
    key: '1/container/app',
    kind: 'container',
    name: 'Frontend',
    subtitle: 'Local',
  },
];

function setup(
  mode: 'inspect' | 'device' | 'cable',
  selection?: Selection,
  readOnly = false
) {
  const onChange = vi.fn<(body: DiagramBody, target?: Selection) => void>();
  const onSelect = vi.fn();
  const onMode = vi.fn();
  const onEditingChange = vi.fn();
  const { unmount } = render(
    <InfrastructureInspector
      body={body}
      nodes={nodes}
      selection={selection}
      readOnly={readOnly}
      mode={mode}
      onChange={onChange}
      onSelect={onSelect}
      onMode={onMode}
      onEditingChange={onEditingChange}
    />
  );
  return {
    user: userEvent.setup(),
    onSelect,
    onMode,
    onChange,
    onEditingChange,
    unmount,
  };
}

function button(name: string | RegExp) {
  return screen.getByRole('button', { name });
}

function select(name: string) {
  return screen.getByRole('combobox', { name });
}

test('adds eight switch ports in a selected rack and validates duplicate names before applying', async () => {
  const { user, onChange, onMode } = setup('device', { node: 'device/r1' });
  await user.type(screen.getByLabelText('Name'), 'Switch A');
  expect(select('Location')).toHaveValue('r1');
  await user.click(button('Add 8 ports'));
  const port = screen.getByLabelText('Port 1 name');
  await user.clear(port);
  await user.type(port, '2');
  await user.click(button('Create device'));
  expect(screen.getByRole('alert')).toHaveTextContent('unique port names');
  expect(onChange).not.toHaveBeenCalled();
  await user.clear(port);
  await user.type(port, 'uplink');
  await user.type(screen.getByLabelText('Port 1 VLAN'), '12');
  await user.click(button('Create device'));
  const [result, target] = onChange.mock.calls[0];
  const added = result.devices[3];
  expect(added).toMatchObject({
    kind: 'switch',
    name: 'Switch A',
    parentId: 'r1',
  });
  expect(added.ports).toHaveLength(8);
  expect(added.ports[0]).toEqual({ name: 'uplink', vlan: 12 });
  expect(target).toEqual({ node: `device/${added.id}` });
  expect(onMode).toHaveBeenCalledWith('inspect');
});

test('updates cable ends atomically when a linked port changes name', async () => {
  const { user, onChange } = setup('inspect', { node: 'device/sw' });
  await user.click(button('Edit device'));
  expect(button('Remove port 1')).toBeDisabled();
  await user.click(button('Remove port 2'));
  await user.type(screen.getByLabelText('Port 1 name'), '-up');
  await user.click(button('Apply changes'));
  const [result] = onChange.mock.calls[0];
  expect(result.devices[2].ports).toEqual([{ name: 'eth0-up', vlan: 42 }]);
  expect(result.links[0].fromPort).toBe('eth0-up');
  expect(result.links[1].toPort).toBe('eth0-up');
  expect(body.links[0].fromPort).toBe('eth0');
});

test('offers available physical ports and uses exact Docker IDs', async () => {
  const { user, onChange } = setup('cable', { node: 'device/sw' });
  expect(select('From')).toHaveValue('device/sw');
  expect(
    within(select('To')).queryByRole('option', { name: /Missing/ })
  ).not.toBeInTheDocument();
  expect(
    within(select('To')).getByRole('option', { name: /Core/ })
  ).toBeDisabled();
  expect(
    within(select('From port')).getByRole('option', { name: /eth0/ })
  ).toBeDisabled();
  await user.selectOptions(select('From port'), 'eth1');
  await user.selectOptions(select('To'), '1/container/app');
  await user.type(screen.getByLabelText('VLAN'), '8');
  await user.click(button('Create cable'));
  const [result] = onChange.mock.calls[0];
  expect(result.links[2]).toMatchObject({
    from: 'device/sw',
    to: '1/container/app',
    fromPort: 'eth1',
    toPort: '',
    vlan: 8,
  });
});

test('reconnects a missing endpoint and removes its obsolete coordinates', async () => {
  const { user, onChange } = setup('inspect', { cable: 'app' });
  await user.click(button('Edit cable'));
  expect(select('From')).toHaveValue('1/container/missing');
  await user.selectOptions(select('From'), '1/container/app');
  await user.click(button('Apply changes'));
  const [result] = onChange.mock.calls[0];
  expect(result.links[1].from).toBe('1/container/app');
  expect(result.positions['1/container/missing']).toBeUndefined();
});

test('requires confirmation and removes connected links and coordinates with a device', async () => {
  const { user, onChange } = setup('inspect', { node: 'device/sw' });
  await user.click(button('Remove'));
  expect(onChange).not.toHaveBeenCalled();
  await user.click(button('Confirm removal'));
  const [result] = onChange.mock.calls[0];
  expect(result.devices).toHaveLength(2);
  expect(result.links).toEqual([]);
  expect(result.positions).toEqual({ '1/host': { x: 14, y: 2 } });
});

test('moves child devices to the parent of a removed rack', async () => {
  const { user, onChange } = setup('inspect', { node: 'device/r1' });
  await user.click(button('Remove'));
  await user.click(button('Confirm removal'));
  const [result] = onChange.mock.calls[0];
  expect(result.devices[1]).toMatchObject({ id: 'sw', parentId: 'dc' });
});

test('read-only diagrams allow following a link without exposing mutation controls', async () => {
  const { user, onSelect } = setup('device', { node: 'device/sw' }, true);
  expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: /edit|remove|connect/i })
  ).not.toBeInTheDocument();
  await user.click(button(/Uplink/));
  expect(onSelect).toHaveBeenCalledWith({ cable: 'up' });
});

test('blocks saving the draft during form edits and releases the guard on cancel or unmount', async () => {
  const { user, onEditingChange, unmount } = setup('inspect', {
    node: 'device/sw',
  });
  await user.click(button('Edit device'));
  expect(onEditingChange).toHaveBeenLastCalledWith(true);
  await user.click(button('Cancel'));
  expect(onEditingChange).toHaveBeenLastCalledWith(false);
  await user.click(button('Edit device'));
  expect(onEditingChange).toHaveBeenLastCalledWith(true);
  unmount();
  expect(onEditingChange).toHaveBeenLastCalledWith(false);
});
