import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { CollectorPanel } from './CollectorPanel';

test('installs Vector only on the confirmed Agent host and shows shared routes', async () => {
  const url = '/api/stacks/log-mappings/collector';
  const actions: string[] = [];
  function status() {
    return HttpResponse.json({
      HostID: 'host-id',
      Problem: '',
      ContainerID: actions.length ? 'verified-container' : '',
      Running: actions.length > 0,
      Readers: actions.length ? { x: 1, y: 2 } : null,
    });
  }
  server.use(
    http.get(url, status),
    http.post(url, ({ request }) => {
      const q = new URL(request.url).searchParams;
      expect(q.get('environmentId')).toBe('2');
      expect(q.get('hostId')).toBe('host-id');
      actions.push(String(q.get('action')));
      return status();
    })
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  const install = await screen.findByRole('button', { name: 'Install Vector' });
  await user.click(install);
  expect(screen.getByText(/privileged access/)).toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: 'Cancel' }));
  expect(actions).toEqual([]);
  await user.click(install);
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  expect(
    await screen.findByText('3 configured replica routes')
  ).toBeInTheDocument();
  expect(actions).toEqual(['install']);
  expect(screen.getByRole('button', { name: 'Stop Vector' })).toBeEnabled();
  expect(screen.queryByRole('button', { name: 'Remove collector' })).toBeNull();
});
