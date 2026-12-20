import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';

import type { Traffic } from './trafficProjection';
import { RouteChanges } from './RouteChanges';

const host = { Id: 3, Name: 'Lab', Type: 2 };
const route: Traffic['Routes'][number] = {
  ID: 'be_1',
  Kind: 'compose',
  Host: 'shop.example',
  Path: '/',
  Address: '127.0.0.1',
  Port: 8080,
  HTTPSPort: 0,
  Maintenance: false,
  Redirect: false,
  Targets: [
    {
      StackID: 7,
      CreationDate: 10,
      Service: 'web',
      Address: '',
      Port: 80,
      Weight: 100,
      TLS: false,
      Backup: false,
      Canary: false,
    },
  ],
};
const current: Traffic = {
  Installed: true,
  ContainerID: 'gw',
  Status: 'Synced',
  Revision: 4,
  Created: 400,
  NetworkMode: 'bridge',
  Routes: [route],
};
const older = { ...current, Revision: 3, Created: 300, Routes: [] };

function setup(history: Traffic[]) {
  const onSelect = vi.fn();
  const props = { host, onSelect };
  const { rerender } = render(<RouteChanges {...props} history={history} />);
  return {
    onSelect,
    user: userEvent.setup(),
    update: (newHistory: Traffic[]) =>
      rerender(<RouteChanges {...props} history={newHistory} />),
  };
}

test('compares confirmed routes by generated backend ID and only links to current routes', async () => {
  const { user, onSelect } = setup([
    current,
    { ...older, Routes: [{ ...route, ID: 'be_2', Host: 'old.example' }] },
  ]);
  expect(screen.getByText('Added')).toBeVisible();
  expect(screen.getByText('Removed')).toBeVisible();
  expect(screen.getByText('old.example/')).toBeVisible();
  expect(screen.queryByRole('button', { name: /old.example/ })).toBeNull();
  await user.click(screen.getByRole('button', { name: /shop.example/ }));
  expect(onSelect).toHaveBeenCalledWith('be_1');
});

test('shows changes in stack identity, listener and flags even when the label stayed the same', () => {
  const changed = {
    ...route,
    HTTPSPort: 443,
    Redirect: true,
    Maintenance: true,
    Targets: [{ ...route.Targets[0], CreationDate: 42 }],
  };
  setup([
    { ...current, Routes: [changed] },
    { ...older, Routes: [route] },
  ]);
  expect(screen.getByText('Changed')).toBeVisible();
  expect(screen.getByText(/#7\/42/)).toBeVisible();
  expect(screen.getByText(/#7\/10/)).toBeVisible();
  expect(screen.getByText(/HTTPS/)).toBeVisible();
  expect(screen.getByText(/maintenance/i)).toBeVisible();
});

test('shows access logging changes for an otherwise unchanged route', () => {
  setup([
    { ...current, Routes: [{ ...route, AccessLog: true }] },
    { ...older, Routes: [{ ...route, AccessLog: false }] },
  ]);
  expect(screen.getByText('Changed')).toBeVisible();
  expect(screen.getByText(/logging on/)).toBeVisible();
  expect(screen.getByText(/logging off/)).toBeVisible();
});

test('keeps chronological ordering, prevents stale navigation and follows retention', async () => {
  const initial = {
    ...older,
    Revision: 1,
    Created: 100,
    Routes: [{ ...route, Host: 'old.example' }],
  };
  const { user, update } = setup([current, older, initial]);
  const before = screen.getByRole('combobox', { name: 'From revision' });
  const after = screen.getByRole('combobox', { name: 'To revision' });
  expect(before).toHaveValue('3');
  expect(after).toHaveValue('4');
  await user.selectOptions(after, '3');
  expect(before).toHaveValue('1');
  expect(screen.queryByRole('button', { name: /old.example/ })).toBeNull();
  update([{ ...current, Revision: 5 }, current]);
  expect(before).toHaveValue('4');
  expect(after).toHaveValue('5');
  expect(screen.getByText(/No routing changes/)).toBeVisible();
});

test('compares external server targets with weights, TLS and failover', () => {
  const proxy = {
    ...route,
    Kind: 'http_shared' as const,
    Targets: [
      {
        ...route.Targets[0],
        StackID: 0,
        CreationDate: 0,
        Service: '',
        Address: '2001:db8::1',
        Port: 443,
      },
    ],
  };
  const changed = {
    ...proxy,
    Targets: [{ ...proxy.Targets[0], TLS: true, Backup: true, Weight: 10 }],
  };
  setup([
    { ...current, Routes: [changed] },
    { ...older, Routes: [proxy] },
  ]);
  expect(
    screen.getByText(/\[2001:db8::1\]:443.*weight 10.*backup.*TLS/)
  ).toBeVisible();
});

test('empty and single revision have explicit coverage', () => {
  const { update } = setup([]);
  expect(screen.getByText(/No applied revisions/)).toBeVisible();
  update([current]);
  expect(screen.getByText(/Only one applied revision/)).toBeVisible();
  expect(screen.queryByRole('table')).toBeNull();
});
