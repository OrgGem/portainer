import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { CollectorPanel } from './CollectorPanel';

const url = '/api/stacks/log-mappings/collector';

async function openPanel() {
  server.use(
    http.get(url, () =>
      HttpResponse.json({
        ContainerID: 'verified',
        Running: true,
        SyncState: 'Synced',
        HostID: 'host',
        Storage: { HostWorker: true },
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <CollectorPanel
      environments={[{ ID: 2, Name: 'Remote', Agent: true }]}
      initial="2"
    />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  await user.click(
    await screen.findByRole('button', { name: 'View delivery and retention' })
  );
  return user;
}

test('shows per-rule pressure and saves a policy only after a matching preview and confirmation', async () => {
  let days = 7;
  const changes: unknown[] = [];
  server.use(
    http.get(url + '/delivery', ({ request }) => {
      const params = new URL(request.url).searchParams;
      expect(params.get('containerId')).toBe('verified');
      expect(params.get('environmentId')).toBe('2');
      return HttpResponse.json({
        MetricsAvailable: true,
        Rows: [
          {
            RuleID: 'a',
            Source: 'postgres',
            Kind: 'Host',
            Destination: 'Archive',
            Observed: true,
            Sent: 20,
            Buffered: 8,
            Bytes: 90,
            MaxBytes: 100,
            JSONFileSegmentBytes: 10 * 1024,
            Overflow: 5,
            Errors: 1,
            HTTPFailures: 0,
            Discarded: 0,
          },
          {
            RuleID: 'b',
            Source: 'postgres',
            Kind: 'Loki',
            Destination: 'Review',
            Observed: false,
          },
        ],
        Destinations: { dest: 'Archive' },
        Worker: {
          LimitBytes: 1000,
          RemainingBytes: 40,
          Days: { dest: days },
          ManageRetention: true,
          DeleteExpired: true,
          Written: 20,
          Deferred: 2,
        },
      });
    }),
    http.post(url + '/retention', async ({ request }) => {
      const body = await request.json();
      changes.push(body);
      if (changes.length === 1)
        return HttpResponse.json({
          Applied: false,
          PreviewID: 'preview',
          Report: { Continuous: { Files: 2, Bytes: 400 } },
        });
      days = 10;
      return HttpResponse.json({ Applied: true });
    })
  );
  const user = await openPanel();
  expect(await screen.findByText('Buffer at 90%')).toBeVisible();
  expect(
    screen.getByText(/Smallest Docker log segment · 10.0 KiB/)
  ).toBeVisible();
  expect(screen.getByText(/Rapid rotation/)).toBeVisible();
  expect(screen.getByText(/Delivery is pending/)).toBeVisible();
  expect(screen.getByText('Waiting for metrics')).toBeVisible();
  expect(screen.getByText(/10% or less/)).toBeVisible();
  const input = screen.getByRole('spinbutton');
  await user.clear(input);
  const preview = screen.getByRole('button', { name: 'Preview retention' });
  expect(preview).toBeDisabled();
  await user.type(input, '10');
  await user.click(preview);
  const save = await screen.findByRole('button', { name: 'Save retention' });
  expect(save).toBeDisabled();
  expect(screen.getByText(/2 expired files/)).toBeVisible();
  await user.click(screen.getByRole('checkbox', { name: /Allow deletion/ }));
  await user.click(save);
  expect(await screen.findByText(/Archive · 10 days/)).toBeVisible();
  const expected = { Days: 10, DestinationID: 'dest', EnvironmentID: 2 };
  expect(changes).toEqual([
    { ...expected, Confirm: false, PreviewID: '' },
    { ...expected, Confirm: true, PreviewID: 'preview' },
  ]);
});

test('clears unconfirmed changes when an input changes and on an expired preview', async () => {
  server.use(
    http.get(url + '/delivery', () =>
      HttpResponse.json({
        MetricsAvailable: false,
        Destinations: { dest: 'Logs' },
        Worker: {
          Days: { dest: 5 },
          ManageRetention: true,
          DeleteExpired: false,
          LimitBytes: 100,
          RemainingBytes: 90,
        },
      })
    ),
    http.post(url + '/retention', async ({ request }) => {
      const body = await request.json();
      if ((body as { Confirm: boolean }).Confirm)
        return HttpResponse.json({ message: 'expired' }, { status: 409 });
      return HttpResponse.json({
        PreviewID: 'preview',
        Report: { Continuous: { Files: 0, Bytes: 0 } },
      });
    })
  );
  const user = await openPanel();
  const preview = await screen.findByRole('button', {
    name: 'Preview retention',
  });
  expect(screen.getByText(/No current Vector sample/)).toBeVisible();
  await user.click(preview);
  expect(await screen.findByText(/Save 5 days in preview mode/)).toBeVisible();
  await user.clear(screen.getByRole('spinbutton'));
  expect(screen.queryByText('Save retention')).toBeNull();
  await user.type(screen.getByRole('spinbutton'), '0');
  await user.click(preview);
  await user.click(
    await screen.findByRole('checkbox', { name: /Keep files indefinitely/ })
  );
  await user.click(screen.getByRole('button', { name: 'Save retention' }));
  expect(await screen.findByText(/Change unconfirmed/)).toBeVisible();
  expect(screen.queryByText('Save retention')).toBeNull();
});

test('does not show stale metrics or controls after a failed refresh', async () => {
  server.use(
    http.get(url + '/delivery', () =>
      HttpResponse.json({
        MetricsAvailable: true,
        Rows: [],
        Worker: {
          LimitBytes: 100,
          RemainingBytes: 20,
          Days: { dest: 7 },
          ManageRetention: false,
        },
      })
    )
  );
  const user = await openPanel();
  expect(await screen.findByText(/Read only/)).toBeVisible();
  expect(screen.queryByRole('spinbutton')).toBeNull();
  server.use(
    http.get(url + '/delivery', () =>
      HttpResponse.json({ message: 'offline' }, { status: 409 })
    )
  );
  await user.click(screen.getByRole('button', { name: 'Refresh metrics' }));
  await waitFor(() =>
    expect(screen.getByText(/Live data unavailable/)).toBeVisible()
  );
  expect(screen.queryByText(/20 B free/)).toBeNull();
});

test('flags even a single buffered event with unchanged delivery and clears on progress', async () => {
  let sample = 0;
  server.use(
    http.get(url + '/delivery', () => {
      sample += 1;
      return HttpResponse.json({
        CheckedAt: 30 * sample,
        MetricsAvailable: true,
        Rows: [
          {
            RuleID: 'x',
            Kind: 'Host',
            Observed: true,
            Sent: sample === 3 ? 5 : 4,
            Buffered: sample === 3 ? 0 : 1,
          },
        ],
      });
    })
  );
  const user = await openPanel();
  await screen.findByText(/1 event/);
  expect(screen.queryByText(/no increase in Sent/)).not.toBeInTheDocument();
  const refresh = screen.getByRole('button', { name: 'Refresh metrics' });
  await user.click(refresh);
  expect(await screen.findByText(/no increase in Sent/)).toBeVisible();
  await user.click(refresh);
  await waitFor(() =>
    expect(screen.queryByText(/no increase in Sent/)).not.toBeInTheDocument()
  );
});
