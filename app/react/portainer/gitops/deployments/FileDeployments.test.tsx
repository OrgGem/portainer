import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';

import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { confirm } from '@@/modals/confirm';

import { FileDeployments } from './FileDeployments';

vi.mock('@@/modals/confirm', () => ({ confirm: vi.fn() }));

function setup(allowed = true, canDeploy = true) {
  const calls: unknown[] = [];
  server.use(
    http.get('/api/stacks/42/deployments', ({ request }) => {
      const older = new URL(request.url).searchParams.get('offset') === '10';
      return HttpResponse.json({
        Agent: true,
        Version: 'saved-version',
        CanRedeploy: allowed,
        Status: 1,
        Total: 11,
        Events: [
          {
            ID: 'run',
            Trigger: older ? 'create' : 'update',
            Actor: 'admin',
            Status: 'success',
            Started: 20,
            Finished: 21,
            Reason: 'Compose deployment completed',
          },
        ],
        GrafanaLinks: {
          run: 'https://grafana.example.org/d/logs?var-stack=42',
        },
      });
    }),
    http.post('/api/stacks/42/redeploy', async ({ request }) => {
      calls.push(await request.json());
      return HttpResponse.json({ Status: 'running' }, { status: 202 });
    })
  );
  const Wrapped = withTestQueryProvider(FileDeployments);
  render(<Wrapped stackId={42} stackName="app" canDeploy={canDeploy} />);
  return calls;
}

test('shows Agent history and only sends the saved version after confirmation', async () => {
  const user = userEvent.setup();
  vi.mocked(confirm).mockResolvedValueOnce(false).mockResolvedValueOnce(true);
  const calls = setup();
  expect(await screen.findByText('Docker Agent')).toBeVisible();
  expect(screen.queryByRole('radio')).toBeNull();
  expect(screen.queryByText('Save deployment settings')).toBeNull();
  expect(screen.queryByText('Revision')).toBeNull();
  expect(
    screen.getByRole('link', { name: 'View deployment logs' })
  ).toHaveAttribute('href', 'https://grafana.example.org/d/logs?var-stack=42');
  await user.click(screen.getByRole('button', { name: 'Older' }));
  await screen.findByText(/create · admin/);
  const redeploy = screen.getByRole('button', { name: 'Redeploy stack' });
  await user.click(redeploy);
  expect(calls).toEqual([]);
  await user.click(redeploy);
  await waitFor(() => expect(calls).toEqual([{ Version: 'saved-version' }]));
  expect(await screen.findByText(/update · admin/)).toBeVisible();
});

test.each([
  [false, true],
  [true, false],
])(
  'keeps deployment history read-only when permissions or stack state disallow redeployment (%s, %s)',
  async (allowed, canDeploy) => {
    setup(allowed, canDeploy);
    expect(await screen.findByText(/update · admin/)).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Redeploy stack' })).toBeNull();
  }
);
