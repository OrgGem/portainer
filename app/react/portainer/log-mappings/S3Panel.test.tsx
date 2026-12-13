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
