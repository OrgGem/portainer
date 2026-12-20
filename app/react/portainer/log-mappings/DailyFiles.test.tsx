import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { DailyFiles } from './DailyFiles';
import { presets, Rule } from './format';

const url = '/api/stacks/log-mappings/daily';
const rule: Rule = {
  ID: 'abc',
  SourceName: 'orders',
  SourceID: 'stack/1/2',
  Version: 2,
  Previous: null,
  Definition: {
    Stream: 'both',
    Parser: 'json',
    Path: 'orders',
    TemplateID: 'http',
    DestinationID: 'host',
    Service: '',
    Format: presets[1].Format,
  },
};

function setup(dirty = false) {
  const sent: unknown[] = [];
  const status = { HostID: 'host', CollectorID: 'vector', State: 'Disabled' };
  server.use(
    http.get(url, () => HttpResponse.json(status)),
    http.post(url, async ({ request }) => {
      const body = (await request.json()) as { Action: string };
      sent.push(body);
      switch (body.Action) {
        case 'preview':
          return HttpResponse.json({
            Filename: 'order_20240201.log',
            Line: 'sample',
            From: '2024-02-01T00:00:00Z',
            Until: '2024-02-02T00:00:00Z',
          });
        case 'enable':
          return HttpResponse.json({
            ...status,
            State: 'Started',
            Schedule: { ...body, WorkerID: 'worker' },
          });
        case 'sync':
          return HttpResponse.json({
            ...status,
            Report: {
              At: '2024-02-02T00:15:00Z',
              Results: [
                { Date: '2024-02-01', Status: 'Published', Rows: 4, Bytes: 32 },
              ],
            },
          });
        default:
          return HttpResponse.json(status);
      }
    })
  );
  const Component = withTestQueryProvider(() => (
    <DailyFiles
      environmentId={4}
      rule={rule}
      dirty={dirty}
      source={{
        ID: rule.SourceID,
        Name: 'orders',
        StackID: 1,
        Services: ['web', 'db'],
        Containers: [],
      }}
    />
  ));
  render(<Component />);
  return { user: userEvent.setup(), sent };
}

test('previews independent trim settings and never sends the sample to a worker', async () => {
  const { user, sent } = setup();
  await user.click(screen.getByText('Daily files'));
  const name = await screen.findByLabelText(
    'Filename pattern including extension'
  );
  expect(
    screen.getByText(/single-field records before trimming/)
  ).toBeVisible();
  fireEvent.change(name, { target: { value: 'order_{YYYYMMDD}.log' } });
  fireEvent.change(
    screen.getByLabelText('File date for preview or manual sync'),
    { target: { value: '2024-02-01' } }
  );
  await user.selectOptions(screen.getByLabelText('Archive service'), 'db');
  await user.selectOptions(screen.getByLabelText('Sync frequency'), '60');
  await user.selectOptions(screen.getByLabelText('Trim start'), 'space');
  await user.selectOptions(screen.getByLabelText('Trim end'), 'custom');
  expect(screen.getByText('Preview output')).toBeDisabled();
  await user.type(screen.getByLabelText('Characters to trim at end'), ' !');
  await user.type(
    screen.getByLabelText('Optional sample line for preview'),
    ' sample!! '
  );
  await user.click(screen.getByText('Preview output'));
  expect(await screen.findByText('sample')).toBeVisible();
  expect(screen.getByText('order_20240201.log')).toBeVisible();
  expect(sent[0]).toMatchObject({
    Action: 'preview',
    Sample: ' sample!! ',
    Date: '2024-02-01',
    Service: 'db',
    RuleVersion: 2,
    Settings: {
      Pattern: 'order_{YYYYMMDD}.log',
      EveryMinutes: 60,
      Left: { Mode: 'space', Characters: '' },
      Right: { Mode: 'custom', Characters: ' !' },
    },
  });
  expect(screen.getByText('Enable schedule')).toBeDisabled();
  await user.type(
    screen.getByLabelText('Daily directory on Docker host'),
    '/srv/daily'
  );
  expect(screen.queryByText('Output preview')).not.toBeInTheDocument();
  await user.click(screen.getByText('Sync now'));
  expect(await screen.findByText(/Published · 4 rows/)).toBeVisible();
  await user.click(screen.getByText('Enable schedule'));
  const stop = await screen.findByText('Disable schedule');
  expect(name).toBeDisabled();
  expect(sent[1]).toMatchObject({
    Action: 'sync',
    Output: '/srv/daily',
    Date: '2024-02-01',
  });
  expect(sent[2]).toMatchObject({
    Action: 'enable',
    Output: '/srv/daily',
    Service: 'db',
    CollectorID: 'vector',
    HostID: 'host',
  });
  expect(sent[1]).not.toHaveProperty('Sample');
  expect(sent[2]).not.toHaveProperty('Sample');
  await user.click(stop);
  await waitFor(() => expect(name).toBeEnabled());
  expect(name).toHaveValue('order_{YYYYMMDD}.log');
  expect(sent[3]).toEqual({
    Action: 'disable',
    HostID: 'host',
    CollectorID: 'vector',
    WorkerID: 'worker',
  });
});

test('requires saving the Host mapping before using the daily file settings', async () => {
  const { user } = setup(true);
  await user.click(screen.getByText('Daily files'));
  await user.type(
    await screen.findByLabelText('Daily directory on Docker host'),
    '/srv/daily'
  );
  expect(screen.getByText('Preview output')).toBeDisabled();
  expect(screen.getByText('Sync now')).toBeDisabled();
  expect(screen.getByText('Enable schedule')).toBeDisabled();
});

test('disables actions when Daily run time is empty and restores when switching interval', async () => {
  const { user } = setup();
  await user.click(screen.getByText('Daily files'));
  const timeInput = await screen.findByLabelText('Local run time');
  fireEvent.change(timeInput, { target: { value: '' } });
  expect(screen.getByText('Preview output')).toBeDisabled();

  await user.selectOptions(screen.getByLabelText('Sync frequency'), '15');
  expect(screen.queryByLabelText('Local run time')).not.toBeInTheDocument();
  expect(screen.getByText('Preview output')).toBeEnabled();

  await user.selectOptions(screen.getByLabelText('Sync frequency'), '0');
  expect(screen.getByLabelText('Local run time')).toHaveValue('00:15');
  expect(screen.getByText('Preview output')).toBeEnabled();
});
