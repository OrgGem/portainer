import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { RetentionPanel } from './RetentionPanel';

const url = '/api/stacks/log-mappings/retention';
test('requires preview and explicit consent for the selected Host destination', async () => {
  const previews: unknown[] = [];
  const writes: unknown[] = [];
  server.use(
    http.get(url, () =>
      HttpResponse.json({
        Version: 8,
        LimitBytes: 1073741824,
        RemainingBytes: 536870912,
        Destinations: [
          { ID: 'a', Name: 'local' },
          { ID: 'b', Name: 'other' },
        ],
        Policies: null,
        Last: null,
      })
    ),
    http.post(url, async ({ request }) => {
      previews.push(await request.json());
      return HttpResponse.json({
        Continuous: { Files: 2, Bytes: 300 },
        Manual: { Files: 1, Bytes: 200 },
        Failed: 0,
      });
    }),
    http.put(url, async ({ request }) => {
      writes.push(await request.json());
      return new HttpResponse(null, { status: 204 });
    })
  );
  const Panel = withTestQueryProvider(() => (
    <RetentionPanel
      environments={[{ ID: 3, Name: 'Production' }]}
      initial="3"
    />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  const button = await screen.findByRole('button', { name: 'Preview cleanup' });
  const continuous = screen.getByLabelText('Continuous export (days)');
  const manual = screen.getByLabelText('Export now (days)');
  expect(continuous).toHaveValue(14);
  expect(manual).toHaveValue(7);
  const preset = screen.getByLabelText('Retention preset');
  await user.selectOptions(preset, '90/30');
  expect(continuous).toHaveValue(90);
  expect(manual).toHaveValue(30);
  expect(writes).toHaveLength(0);
  await user.selectOptions(preset, '14/7');
  await user.click(button);
  await screen.findByText(/Eligible now · 3 files · 500 B/);
  expect(previews[0]).toMatchObject({
    Version: 8,
    DestinationID: 'a',
    ContinuousDays: 14,
    ManualDays: 7,
    Action: 'preview',
  });
  const enable = 'Enable automatic cleanup';
  expect(screen.getByRole('button', { name: enable })).toBeDisabled();
  await user.click(screen.getByRole('checkbox'));
  await user.clear(continuous);
  expect(
    screen.queryByRole('button', { name: enable })
  ).not.toBeInTheDocument();
  expect(button).toBeDisabled();
  await user.type(continuous, '30');
  await user.click(button);
  expect(await screen.findByRole('button', { name: enable })).toBeDisabled();
  await user.click(screen.getByRole('checkbox'));
  await user.selectOptions(screen.getByLabelText('Host destination'), 'b');
  expect(
    screen.queryByRole('button', { name: enable })
  ).not.toBeInTheDocument();
  expect(writes).toHaveLength(0);
  await user.click(screen.getByRole('button', { name: 'Preview cleanup' }));
  await user.click(await screen.findByRole('checkbox'));
  await user.click(screen.getByRole('button', { name: enable }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({
    Action: 'enable',
    ConfirmDelete: true,
    DestinationID: 'b',
    Version: 8,
    ContinuousDays: 14,
    ManualDays: 7,
  });
});
