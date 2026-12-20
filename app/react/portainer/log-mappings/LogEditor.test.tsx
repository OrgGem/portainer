import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { field, presets, validate, withSearchFields } from './format';
import { LogEditor } from './LogEditor';

function setup(kind: 'Host' | 'S3', saved = false) {
  const source = {
    ID: 'stack/12/99',
    StackID: 12,
    Name: 'shop',
    Services: ['api'],
    Containers: [],
  };
  const rule = {
    ID: 'saved',
    SourceID: source.ID,
    Version: 1,
    Definition: {
      DestinationID: 'dest',
      Path: 'orders',
      Service: 'api',
      Stream: 'both',
      Parser: 'text',
      TemplateID: 'compact',
      Format: presets.find((p) => p.ID === 'compact')?.Format,
    },
  };
  server.use(
    http.get('/api/stacks/log-mappings', () =>
      HttpResponse.json({
        ID: 7,
        Name: 'Lab',
        Sources: [source],
        Config: {
          Version: 1,
          Templates: [],
          Destinations: [{ ID: 'dest', Kind: kind, Name: 'archive' }],
          Rules: saved ? [rule] : [],
        },
      })
    )
  );
  const Component = withTestQueryProvider(
    withTestRouter(() => <LogEditor environmentId={7} stackId={12} />)
  );
  render(<Component />);
  return userEvent.setup();
}

test('new Host rules capture Docker time and replica metadata by default', async () => {
  setup('Host');
  expect(await screen.findByLabelText('Template')).toHaveDisplayValue(
    'Container archive JSON'
  );
  expect(screen.getByLabelText('Format')).toHaveValue('JSONL');
  expect(
    screen
      .getAllByLabelText(/^Source \d+$/)
      .map((el) => el.getAttribute('value'))
  ).toEqual([
    'timestamp',
    'container_id',
    'container_name',
    'service',
    'stream',
    'level',
    'message',
  ]);
  expect(screen.getByLabelText('Type 1')).toHaveValue('timestamp');
  expect(screen.queryByText('Add search fields')).toBeNull();
});

test('a saved Host rule keeps its format until the user adds the missing metadata', async () => {
  const user = setup('Host', true);
  expect(await screen.findByLabelText('Template')).toHaveValue('compact');
  expect(screen.getByText(/Older logs may only identify/)).toBeVisible();
  expect(screen.queryByLabelText('Source 5')).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Add search fields' }));
  expect(screen.getByLabelText('Format')).toHaveValue('CSV');
  expect(screen.getByLabelText('Source 4')).toHaveValue('message');
  expect(screen.getByLabelText('Source 5')).toHaveValue('container_id');
  expect(screen.getByText(/Search new logs by time/)).toBeVisible();
  await user.click(screen.getByRole('button', { name: 'Reset' }));
  expect(screen.queryByLabelText('Source 5')).toBeNull();
});

test('S3 starts with the existing preset and no Host search control', async () => {
  setup('S3');
  expect(await screen.findByLabelText('Template')).toHaveValue('application');
  expect(screen.queryByText('Add search fields')).toBeNull();
  expect(screen.queryByText(/Search new logs by time/)).toBeNull();
});

test('raw text supports parsed input, a plain text preset and hourly Host search', async () => {
  const user = setup('Host');
  const template = await screen.findByLabelText('Template');
  const format = screen.getByLabelText('Format');
  const input = screen.getByLabelText('Input');
  await user.selectOptions(input, 'json');
  await user.selectOptions(format, 'LOG');
  expect(input).toHaveValue('json');
  expect(format).toHaveDisplayValue('Raw text (.log)');
  expect(screen.getByText(/Archive search uses hourly files/)).toBeVisible();
  expect(screen.getByText(/Proposed path/)).toHaveTextContent(/\.log$/);
  expect(screen.queryByText('Add search fields')).toBeNull();
  expect(screen.getByRole('button', { name: 'Save draft rule' })).toBeEnabled();
  const message = screen.getByRole('radio', { name: 'Enable 7' });
  expect(message).toBeChecked();
  await user.click(screen.getByRole('radio', { name: 'Enable 1' }));
  expect(message).not.toBeChecked();
  expect(screen.getByLabelText('Type 1')).toBeDisabled();
  expect(screen.getByLabelText('Type 1')).toHaveValue('string');

  await user.selectOptions(template, 'raw-text');
  expect(input).toHaveValue('text');
  expect(format).toHaveValue('LOG');
  expect(screen.getByLabelText('Source 1')).toHaveValue('message');
  expect(screen.getByLabelText('Type 1')).toHaveValue('string');
  expect(screen.queryByLabelText('Source 2')).toBeNull();
});

test('metadata reuses disabled fields and avoids application field name collisions', () => {
  const original = [
    { ...field('timestamp'), Name: 'time', Enabled: false },
    field('app.container_id'),
  ];
  const Fields = withSearchFields(original, true);
  expect(Fields).toEqual([
    { ...field('timestamp'), Name: 'time' },
    original[1],
    { ...field('container_id'), Name: 'container_id_2' },
  ]);
  expect(validate({ Codec: 'JSONL', Separator: ',', Fields })).toBe('');
  expect(original[0].Enabled).toBe(false);
  expect(withSearchFields(Fields, true)).toBe(Fields);
  expect(withSearchFields(original, false)).toHaveLength(2);
});

test('pasted plain logs can be exported as an entire line or a single discovered field', async () => {
  const user = setup('Host');
  await user.selectOptions(
    await screen.findByLabelText('Template'),
    'raw-text'
  );
  await user.click(screen.getByRole('button', { name: 'Paste logs' }));
  await user.click(screen.getByLabelText('Sample logs'));
  const line = 'INFO order=42 status=201 note="two words"';
  await user.paste(
    [line, '"wrapped log"', '"INFO token=omit"', '{"message":"JSON"}'].join(
      '\n'
    )
  );
  const output = document.querySelector('[data-cy="log-preview"]');
  expect(output?.textContent).toBe(line);
  expect(screen.queryByRole('button', { name: 'Add all shown' })).toBeNull();
  await user.click(screen.getByRole('button', { name: 'Use app.note' }));
  expect(screen.getByLabelText('Source 2')).toHaveValue('app.note');
  expect(screen.getByLabelText('Enable 1')).not.toBeChecked();
  expect(output?.textContent).toBe('two words');
  await user.click(screen.getByLabelText('Enable 1'));
  expect(output?.textContent).toBe(line);
  const select = screen.getByLabelText('Sample event');
  await user.selectOptions(select, '1');
  expect(output?.textContent).toBe('wrapped log');
  await user.selectOptions(select, '2');
  expect(output?.textContent).toBe('INFO token=[REDACTED]');
  await user.selectOptions(select, '3');
  expect(output?.textContent).toBe('{"message":"JSON"}');
  await user.click(screen.getByRole('button', { name: 'Use json input' }));
  expect(output?.textContent).toBe('JSON');
});
