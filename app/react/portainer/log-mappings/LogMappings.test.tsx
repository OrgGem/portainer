import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { vi } from 'vitest';

import { server } from '@/setup-tests/server';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import {
  changeCodec,
  field,
  preview,
  presets,
  validate,
  readSample,
  readPostgresSample,
  selectLogField,
  postgresExample,
  sampleDecision,
  validateFilter,
  example,
  Config,
  Definition,
} from './format';
import { LogEditor } from './LogEditor';
import { LogMappingsView } from './LogMappingsView';

vi.mock('@@/PageHeader', () => ({ PageHeader: () => <h1>Log mappings</h1> }));
vi.mock('@/portainer/services/notifications', () => ({
  notifySuccess: vi.fn(),
}));

test('formats typed fields, missing values and CSV special characters', () => {
  const sample = readSample(
    '{"status":0,"done":false,"raw":"a,\\\"b\\\"","formula":"=42"}'
  );
  const fields = [
    'app.status',
    'app.done',
    'app.raw',
    'app.formula',
    'app.absent',
  ].map((k) => field(k, sample[k]));
  const format = { Codec: 'CSV', Separator: ',', Fields: fields };
  expect(preview(format, sample, false).output).toBe(`0,false,"a,""b""",'=42,`);
  expect(
    JSON.parse(preview({ ...format, Codec: 'JSONL' }, sample, false).output)
  ).toMatchObject({ done: false, status: 0, absent: null });
  expect(validate({ ...format, Fields: [...fields, fields[0]] })).toMatch(
    /Duplicate/
  );
  expect(() => readSample('{"app":[1]}')).toThrow();
  expect(
    preview(presets[4].Format, readSample(example), false).output
  ).toContain('\tstdout\t');
});

test('raw lines retain punctuation and spaces, remove a single quote pair and escape line breaks', () => {
  const format = changeCodec(presets[0].Format, 'LOG');
  function renderLine(message: string) {
    return preview(format, { message }, false, true).output;
  }
  expect(renderLine('"=42, "ok"\r\nnext"')).toBe('=42, "ok"\\r\\nnext');
  expect(renderLine('""ok""')).toBe('"ok"');
  expect(renderLine(' "ok" ')).toBe(' "ok" ');
  expect(renderLine('ok"')).toBe('ok"');
  expect(renderLine('"')).toBe('"');
  expect(renderLine('password=secret')).toBe('password=[REDACTED]');
  expect(renderLine('"token=secret"')).toBe('token=[REDACTED]');
  const fallback = { ...field('message'), Default: '"token=secret"' };
  expect(preview({ ...format, Fields: [fallback] }, {}, false).output).toBe(
    'token=[REDACTED]'
  );
});

test('raw output selects one string field and preserves unselected mappings', () => {
  const format = changeCodec(presets[0].Format, 'LOG');
  expect(format.Fields.filter((f) => f.Enabled)).toEqual([field('message')]);
  expect(format.Fields[0]).toEqual({ ...field('timestamp'), Enabled: false });
  expect(presets[0].Format.Fields[0].Enabled).toBe(true);
  const custom = { ...field('app.status', 0), Name: 'code', Default: '500' };
  const selected = selectLogField(
    { ...format, Fields: [field('message'), custom] },
    1
  );
  expect(validate(selected)).toBe('');
  expect(selected.Fields[1]).toEqual({ ...custom, Type: 'string' });
  expect(preview(selected, { 'app.status': 200 }, false).output).toBe('200');
  expect(preview(selected, {}, false).output).toBe('500');
});

test('raw format prefers message over a timestamp but keeps a single selected string', () => {
  const disabled = { ...field('message'), Enabled: false };
  const original = {
    Codec: 'CSV',
    Separator: '|',
    Fields: [field('timestamp'), disabled],
  };
  expect(changeCodec(original, 'LOG').Fields[1]).toEqual(field('message'));
  const custom = { ...original, Fields: [field('app.line'), disabled] };
  expect(changeCodec(custom, 'LOG')).toEqual({ ...custom, Codec: 'LOG' });
});

test('edits and saves a scoped rule without sending preview data', async () => {
  const config: Config = {
    Version: 7,
    Destinations: [{ ID: 'dest', Kind: 'Host', Name: 'local' }],
    Rules: [],
    Templates: [],
  };
  const saved: { Definition: Definition; Version: number; SourceID: string }[] =
    [];
  server.use(
    http.get('/api/stacks/log-mappings', () =>
      HttpResponse.json({
        ID: 7,
        Name: 'Production',
        Global: true,
        Sources: [
          {
            ID: 'stack/12/99',
            StackID: 12,
            Name: 'shop',
            Services: ['api'],
            Containers: [],
          },
        ],
        Config: config,
      })
    ),
    http.get('/api/stacks/log-mappings/runtime', () =>
      HttpResponse.json({
        HostReady: true,
        VectorRunning: false,
        Job: {},
        Live: {},
      })
    ),
    http.put('/api/stacks/log-mappings', async ({ request }) => {
      const payload = (await request.json()) as (typeof saved)[number];
      saved.push(payload);
      return HttpResponse.json({
        ...config,
        Rules: [
          {
            ID: 'uuid',
            SourceID: payload.SourceID,
            Version: 1,
            Definition: payload.Definition,
          },
        ],
        Version: 8,
      });
    })
  );
  const Component = withTestQueryProvider(
    withTestRouter(() => <LogEditor environmentId={7} stackId={12} />)
  );
  render(<Component />);
  const user = userEvent.setup();
  await user.selectOptions(await screen.findByLabelText('Template'), 'http');
  await user.selectOptions(screen.getByLabelText('Service'), 'api');
  const input = screen.getByLabelText('Output name 5');
  await user.clear(input);
  await user.type(input, 'timestamp');
  const save = screen.getByRole('button', { name: 'Save draft rule' });
  expect(save).toBeDisabled();
  await user.clear(input);
  await user.type(input, 'code');
  await user.click(screen.getByRole('button', { name: 'Move up 5' }));
  await user.click(save);
  await waitFor(() => expect(saved).toHaveLength(1));
  expect(saved[0]).toMatchObject({
    SourceID: 'stack/12/99',
    Version: 7,
    Definition: { Service: 'api', Parser: 'json', TemplateID: 'http' },
  });
  expect(saved[0].Definition.Format.Fields[3].Name).toBe('code');
  expect(JSON.stringify(saved)).not.toContain('req_3824');
  await user.selectOptions(screen.getByLabelText('Template'), 'postgres');
  expect(screen.getByLabelText('Input')).toHaveValue('postgres');
  const add = screen.getByRole('button', { name: 'Add condition' });
  await user.click(add);
  expect(save).toBeDisabled();
  await user.type(screen.getByLabelText('Filter value 1'), 'app_a');
  await user.click(add);
  await user.selectOptions(
    screen.getByLabelText('Filter operator 2'),
    'contains'
  );
  await user.type(screen.getByLabelText('Filter value 2'), 'app-b');
  expect(screen.getByText('Sample excluded by filter')).toBeVisible();
  await user.selectOptions(screen.getByLabelText('Match conditions'), 'OR');
  expect(screen.getByText('Sample matches filter')).toBeVisible();
  await user.selectOptions(screen.getByLabelText('Input'), 'text');
  expect(save).toBeEnabled();
  expect(screen.getByLabelText('Filter field 1')).toHaveValue('app.user');
  await user.selectOptions(screen.getByLabelText('Input'), 'postgres');
  await user.click(save);
  await waitFor(() => expect(saved).toHaveLength(2));
  expect(saved[1].Definition.Filter).toEqual({
    Mode: 'OR',
    Conditions: [
      { Source: 'app.user', Operator: 'equals', Value: 'app_a' },
      { Source: 'app.application_name', Operator: 'contains', Value: 'app-b' },
    ],
  });
  expect(JSON.stringify(saved)).not.toContain('SELECT owner_name');
  await user.click(screen.getByRole('button', { name: 'Remove condition 1' }));
  await user.click(screen.getByRole('button', { name: 'Remove condition 1' }));
  expect(screen.queryByLabelText('Filter value 1')).not.toBeInTheDocument();
});

test('filters the inventory by replica id, environment and raw output', async () => {
  const requests: URLSearchParams[] = [];
  server.use(
    http.get('/api/stacks/log-mappings', ({ request }) => {
      requests.push(new URL(request.url).searchParams);
      return HttpResponse.json({
        Environments: [{ ID: 7, Name: 'Prod' }],
        Templates: [],
        Total: 1,
        ContainerCount: 1,
        Items: [
          {
            ID: 'a',
            Name: 'shop',
            StackID: 12,
            Environment: { ID: 7, Name: 'Prod' },
            Containers: [{ ID: 'abc123', Name: 'shop-api-1' }],
            TemplateID: 'http',
          },
        ],
      });
    })
  );
  const Component = withTestQueryProvider(withTestRouter(LogMappingsView));
  render(<Component />);
  const user = userEvent.setup();
  await user.click(await screen.findByText('1 container'));
  await user.click(screen.getByText('All rules for abc123'));
  await waitFor(() => expect(requests.at(-1)?.get('q')).toBe('abc123'));
  expect(requests.at(-1)?.get('environmentId')).toBe('7');
  await user.selectOptions(screen.getByLabelText('Format'), 'LOG');
  await user.click(screen.getByRole('button', { name: 'Apply filters' }));
  await waitFor(() => expect(requests.at(-1)?.get('codec')).toBe('LOG'));
});

test('PostgreSQL samples distinguish completed statements, SQL errors and other events', () => {
  const raw = JSON.parse(postgresExample);
  expect(readPostgresSample(postgresExample)).toMatchObject({
    'app.status': 'success',
    'app.datetime': '2026-12-13T07:30:53.157Z',
    'app.event_action': 'SELECT',
    'app.query_string':
      'SELECT owner_name, hits FROM counters WHERE owner_name = current_user;',
  });
  expect(
    readPostgresSample(
      JSON.stringify({
        ...raw,
        error_severity: 'ERROR',
        statement: 'SELECT 1/0;',
      })
    )
  ).toMatchObject({ 'app.status': 'error', 'app.query_string': 'SELECT 1/0;' });
  expect(
    readPostgresSample(
      JSON.stringify({ ...raw, message: 'statement: SELECT 1;' })
    )
  ).toBeNull();
  expect(
    sampleDecision(
      {
        Mode: 'OR',
        Conditions: [
          { Source: 'app.user', Operator: 'regex', Value: 'app_.*' },
        ],
      },
      readSample(postgresExample)
    )
  ).toBeUndefined();
  expect(
    validateFilter({
      Mode: 'AND',
      Conditions: [{ Source: 'app.token', Operator: 'contains', Value: 'a' }],
    })
  ).toContain('non-sensitive');
});
