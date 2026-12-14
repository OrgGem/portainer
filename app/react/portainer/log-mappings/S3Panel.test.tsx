import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { S3Panel } from './S3Panel';

test('links only the selected catalog fingerprint and checks Lifecycle on request', async () => {
  const requests: unknown[] = [];
  const url = '/api/stacks/log-mappings';
  server.use(
    http.get(url + '/s3', () =>
      HttpResponse.json({
        Version: 5 + requests.length,
        Destinations: [{ ID: 'd', Name: 'Archive' }],
        Active: {},
        Bindings: requests.length ? { d: 'xyz' } : null,
        Targets: [
          {
            Name: 'Approved',
            Bucket: 'approved-logs',
            Binding: 'xyz',
            Region: 'us-east-1',
            Prefix: 'billing',
          },
        ],
      })
    ),
    http.put(url, async ({ request }) => {
      requests.push(await request.json());
      return HttpResponse.json({});
    }),
    http.post(url + '/s3', ({ request }) => {
      const q = new URL(request.url).searchParams;
      expect(q.get('environmentId')).toBe('1');
      expect(q.get('destinationId')).toBe('d');
      return HttpResponse.json({
        Versioning: 'Enabled',
        ObjectLock: 'Unknown',
        Lifecycle: 'Checked',
        Rules: [{ Prefix: 'manual/', Days: 7, NoncurrentDays: 14 }],
      });
    })
  );
  const Panel = withTestQueryProvider(() => (
    <S3Panel environments={[{ ID: 1, Name: 'Local' }]} initial="1" />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  const bucket = await screen.findByLabelText('Approved bucket');
  const link = screen.getByRole('button', { name: 'Link destination' });
  expect(link).toBeDisabled();
  await user.selectOptions(bucket, 'xyz');
  expect(
    screen.getByText('s3://approved-logs/billing/env-1/s3-d/')
  ).toBeInTheDocument();
  expect(screen.queryByText('Check Lifecycle')).not.toBeInTheDocument();
  await user.click(link);
  const check = await screen.findByRole('button', { name: 'Check Lifecycle' });
  expect(requests).toEqual([
    { Action: 'bind-s3', ID: 'd', Version: 5, Binding: 'xyz' },
  ]);
  await user.click(check);
  expect(
    await screen.findByText(/manual\/ · Current 7 days · Noncurrent 14 days/)
  ).toBeInTheDocument();
});

test('drafts only a scoped continuous lifecycle for a managed Agent', async () => {
  server.use(
    http.get('/api/stacks/log-mappings/s3', () =>
      HttpResponse.json({
        Agent: true,
        Managed: true,
        Version: 1,
        Destinations: [{ ID: 'd', Name: 'Archive' }],
        Bindings: { d: 'hash' },
        Active: {},
        Targets: [
          {
            Name: 'Bucket',
            Bucket: 'approved',
            Region: 'us-east-1',
            Prefix: 'service',
            Binding: 'hash',
            BatchMiB: 1,
            BatchSeconds: 2,
          },
        ],
      })
    )
  );
  const Panel = withTestQueryProvider(() => (
    <S3Panel environments={[{ ID: 2, Name: 'Agent' }]} initial="2" />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  await user.click(await screen.findByText('Draft S3 Lifecycle rules'));
  expect(screen.getByText(/up to 1 MiB or 2 seconds/)).toBeInTheDocument();
  expect(screen.queryByText('Check Lifecycle')).not.toBeInTheDocument();
  expect(
    screen.queryByLabelText(/Manual export retention/)
  ).not.toBeInTheDocument();
  const days = screen.getByLabelText(/Continuous log retention/);
  await user.type(days, '4000');
  expect(screen.getByRole('alert')).toBeInTheDocument();
  await user.clear(days);
  await user.type(days, '30');
  const preview = screen.getByLabelText('S3 Lifecycle preview');
  expect(JSON.parse(preview.textContent || '')).toEqual({
    Rules: [
      {
        ID: 'portainer-d-continuous',
        Status: 'Enabled',
        Filter: { Prefix: 'service/env-2/s3-d/continuous/' },
        Expiration: { Days: 30 },
      },
    ],
  });
});
