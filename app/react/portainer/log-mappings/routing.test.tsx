import { render, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { changeMapping, RoutingProgress } from './routing';

const url = '/api/stacks/log-mappings';
const operation = { ID: 'routing-12', Revision: 12 };
test('accepts a saved intent without treating it as applied', async () => {
  server.use(
    http.put(url, ({ request }) => {
      const params = new URL(request.url).searchParams;
      expect(params.get('track')).toBe('true');
      expect(params.get('environmentId')).toBe('7');
      return HttpResponse.json(
        {
          Version: 5,
          Rules: [],
          Templates: [],
          Destinations: [],
          Operation: operation,
        },
        { status: 202 }
      );
    })
  );
  const result = await changeMapping(7, {
    Action: 'stop',
    ID: 'gone',
    Version: 4,
  });
  expect(result.pending).toEqual(operation);
  expect(result.config).not.toHaveProperty('Operation');
  expect(result.config.Version).toBe(5);
});

test.each([
  ['old request', { Request: { ID: 'old', Revision: 11 } }, 'alert'],
  ['pending stop', { PendingStop: true }, 'status'],
  ['not confirmed', { AppliedRevision: 11 }, 'status'],
  ['offline', { Offline: true }, 'status'],
  ['rollback', { SyncState: 'Rolled back' }, 'status'],
] as const)(
  'keeps %s distinct from a confirmed change',
  async (_, change, role) => {
    let observed = '';
    server.use(
      http.get(url + '/collector', ({ request }) => {
        observed = new URL(request.url).searchParams.get('requestId') || '';
        return HttpResponse.json({
          Request: operation,
          DesiredRevision: 12,
          AppliedRevision: 12,
          SyncState: 'Synced',
          Running: true,
          ...change,
        });
      })
    );
    const Panel = withTestQueryProvider(() => (
      <RoutingProgress environmentId={7} request={operation} />
    ));
    render(<Panel />);
    await waitFor(() => expect(observed).toBe(operation.ID));
    expect(await screen.findByRole(role)).toBeInTheDocument();
  }
);

test('hides pending notice once the correct revision is verified', async () => {
  server.use(
    http.get(url + '/collector', () =>
      HttpResponse.json({
        Request: operation,
        DesiredRevision: 12,
        AppliedRevision: 12,
        SyncState: 'Synced',
        Running: true,
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <RoutingProgress environmentId={7} request={operation} />
  ));
  render(<Panel />);
  expect(screen.getByRole('status')).toHaveTextContent('Revision 12 saved');
  await waitFor(() => expect(screen.queryByRole('status')).toBeNull());
});
