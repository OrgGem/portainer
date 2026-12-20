import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { vi } from 'vitest';

import { server } from '@/setup-tests/server';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { field, preview, validate, presets, gatewayExample } from './format';
import { LogEditor } from './LogEditor';
import { clientAddress, includeFields, parseSamples } from './samples';

vi.mock('@/portainer/services/notifications', () => ({
  notifySuccess: vi.fn(),
}));

test('detects nested IP fields, avoids duplicate names and reuses disabled rows', () => {
  const { Samples, Skipped } = parseSamples(
    '{"client":{"ip":"203.0.113.8"},"remote_addr":"203.0.113.9","token":"omit","list":[1],"meta":{"status":200},"status":201}\ninvalid',
    'json'
  );
  expect(Skipped).toBe(1);
  const event = Samples[0];
  expect(event.Limited).toBe(true);
  expect(event.Fields).not.toHaveProperty(['app.token']);
  expect(event.Fields).not.toHaveProperty(['app.list']);
  expect(clientAddress('app.client.ip')).toBe(true);
  expect(clientAddress('app.x_forwarded_for')).toBe(false);
  const initial = [{ ...field('app.status'), Name: 'code', Enabled: false }];
  const added = includeFields(
    initial,
    [
      'app.client.ip',
      'app.remote_addr',
      'app.status',
      'app.meta.status',
      'app.token',
    ],
    event
  );
  expect(added.map((f) => f.Name)).toEqual([
    'code',
    'client_ip',
    'remote_addr',
    'status',
  ]);
  expect(added[0].Enabled).toBe(true);
  expect(includeFields(added, ['app.client.ip'], event)).toEqual(added);
  expect(validate({ Codec: 'JSONL', Separator: ',', Fields: added })).toBe('');
});

test('detects Common / Combined logs and previews typed status without query parameters', () => {
  const { Samples } = parseSamples(
    '2001:db8::1 - - [14/Dec/2026:10:21:36 +0000] "GET /orders?token=omit HTTP/1.1" 200 642 "-" "Example"',
    'text'
  );
  const event = Samples[0];
  expect(event.Parser).toBe('access');
  const Fields = includeFields(
    [],
    ['app.client_ip', 'app.status', 'app.path'],
    event
  );
  const result = preview(
    { Codec: 'JSONL', Separator: ',', Fields },
    event.Fields,
    false
  );
  expect(JSON.parse(result.output)).toEqual({
    client_ip: '2001:db8::1',
    status: 200,
    path: '/orders',
  });
  expect(JSON.stringify(event)).not.toContain('omit');
});

test('falls back to plain text when a text sample starts with { but is not valid JSON', () => {
  const plain = parseSamples('{worker-1} started', 'text');
  expect(plain.Skipped).toBe(0);
  expect(plain.Samples).toHaveLength(1);
  expect(plain.Samples[0].Parser).toBe('text');
  expect(plain.Samples[0].Fields.message).toBe('{worker-1} started');

  const strictJson = parseSamples('{worker-1} started', 'json');
  expect(strictJson.Samples).toHaveLength(0);
  expect(strictJson.Skipped).toBe(1);
});

test('reads once on demand, maps the selected event and saves only the definition', async () => {
  const id = 'a'.repeat(64);
  const config = {
    Version: 7,
    Destinations: [{ ID: 'dest', Kind: 'Host', Name: 'local' }],
    Rules: [],
    Templates: [],
  };
  const reads: unknown[] = [];
  const writes: unknown[] = [];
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
            Containers: [{ ID: id, Name: 'api-1', Service: 'api' }],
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
    http.post('/api/stacks/log-mappings/sample', async ({ request }) => {
      reads.push([
        new URL(request.url).searchParams.get('environmentId'),
        await request.json(),
      ]);
      return HttpResponse.json({
        Samples: ['203.0.113.8', '203.0.113.25'].map((ip) => ({
          Parser: 'json',
          Fields: {
            'app.client.ip': ip,
            'app.http.status': 201,
            timestamp: '2026-12-14T09:33:11Z',
          },
          Limited: false,
        })),
        Skipped: 0,
      });
    }),
    http.put('/api/stacks/log-mappings', async ({ request }) => {
      const change = (await request.json()) as {
        Definition: unknown;
        SourceID: string;
      };
      writes.push(change);
      return HttpResponse.json({
        ...config,
        Version: 8,
        Rules: [
          {
            ID: 'rule',
            Version: 1,
            Definition: change.Definition,
            SourceID: change.SourceID,
          },
        ],
      });
    })
  );
  const Component = withTestQueryProvider(
    withTestRouter(() => <LogEditor environmentId={7} stackId={12} />)
  );
  render(<Component />);
  const user = userEvent.setup();
  function button(name: string) {
    return screen.getByRole('button', { name });
  }
  await user.selectOptions(await screen.findByLabelText('Service'), 'api');
  await user.click(button('Paste logs'));
  await user.click(screen.getByLabelText('Sample logs'));
  await user.paste('{"remote_addr":"192.0.2.1"}');
  expect(button('Use json input')).toBeVisible();
  expect(reads).toHaveLength(0);
  await user.click(button('Read recent logs'));
  await user.click(
    await screen.findByRole('button', { name: 'Use json input' })
  );
  await user.type(screen.getByLabelText('Find detected fields'), 'ip');
  expect(
    screen.queryByRole('button', { name: 'Add app.http.status' })
  ).not.toBeInTheDocument();
  await user.click(button('Add app.client.ip'));
  expect(button('Add app.client.ip')).toBeDisabled();
  expect(screen.getByText(/"client_ip": "203.0.113.8"/)).toBeVisible();
  await user.selectOptions(screen.getByLabelText('Sample event'), '1');
  expect(screen.getByText(/"client_ip": "203.0.113.25"/)).toBeVisible();
  expect(reads).toEqual([
    [
      '7',
      {
        ContainerID: id,
        SourceID: 'stack/12/99',
        Stream: 'both',
        Parser: 'text',
      },
    ],
  ]);
  await user.click(button('Save draft rule'));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({
    Definition: {
      Parser: 'json',
      Service: 'api',
      Format: {
        Fields: expect.arrayContaining([
          expect.objectContaining({
            Source: 'app.client.ip',
            Name: 'client_ip',
          }),
        ]),
      },
    },
  });
  expect(JSON.stringify(writes)).not.toMatch(
    /203\.0\.113|192\.0\.2|2026-12-14|Samples/
  );
});

test('the HAProxy template keeps status and bytes numeric and the target service visible', () => {
  const template = presets.find((t) => t.ID === 'haproxy');
  expect(template).toBeDefined();
  if (!template) return;
  const data = parseSamples(gatewayExample, 'json').Samples[0].Fields;
  const result = preview(template.Format, data, false, true);
  expect(result.missing).toBe(0);
  expect(JSON.parse(result.output)).toMatchObject({
    client_ip: '203.0.113.8',
    status: 200,
    bytes: 642,
    duration_ms: 12,
    target: '7/111/web',
  });
});

test('switches two-way between Visual fields and Raw JSON/YAML config with live preview and validation', async () => {
  const config = {
    Version: 3,
    Destinations: [{ ID: 'dest', Kind: 'Host', Name: 'local' }],
    Rules: [],
    Templates: [],
  };
  const writes: unknown[] = [];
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
      const payload = (await request.json()) as {
        Definition: unknown;
        SourceID: string;
      };
      writes.push(payload);
      return HttpResponse.json({
        ...config,
        Version: 4,
        Rules: [
          {
            ID: 'rule-raw',
            Version: 1,
            Definition: payload.Definition,
            SourceID: payload.SourceID,
          },
        ],
      });
    })
  );

  const Component = withTestQueryProvider(
    withTestRouter(() => <LogEditor environmentId={7} stackId={12} />)
  );
  render(<Component />);
  const user = userEvent.setup();

  await user.selectOptions(await screen.findByLabelText('Service'), 'api');
  await user.selectOptions(screen.getByLabelText('Input'), 'json');

  // Switch to Raw config (JSON)
  await user.click(screen.getByRole('tab', { name: 'Raw config' }));
  const rawInput = screen.getByLabelText(/Raw mapping config/i);
  expect(rawInput).toHaveAttribute('aria-invalid', 'false');
  expect((rawInput as HTMLTextAreaElement).value).toContain('"Codec": "JSONL"');

  // Invalid JSON blocks Save draft rule and shows recovery on Visual switch
  await user.clear(rawInput);
  await user.type(rawInput, '{{invalid');
  expect(rawInput).toHaveAttribute('aria-invalid', 'true');
  expect(
    screen.getByRole('button', { name: 'Save draft rule' })
  ).toBeDisabled();
  expect(
    screen.getByText('Fix the raw config to preview output.')
  ).toBeVisible();

  await user.click(screen.getByRole('tab', { name: 'Visual' }));
  expect(
    screen.getByRole('button', { name: 'Discard raw edits' })
  ).toBeVisible();

  // Switch syntax to YAML and paste valid YAML with fields + filter
  await user.click(screen.getByRole('button', { name: 'YAML' }));
  await user.clear(rawInput);
  await user.paste(
    [
      'Codec: JSONL',
      'Fields:',
      '  - Source: timestamp',
      '    Name: ts',
      '    Type: timestamp',
      '  - Source: app.http.status',
      '    Name: http_status',
      '    Type: integer',
      'Filter:',
      '  Mode: AND',
      '  Conditions:',
      '    - Source: app.level',
      '      Operator: equals',
      '      Value: info',
    ].join('\n')
  );

  expect(rawInput).toHaveAttribute('aria-invalid', 'false');
  expect(screen.getByText(/"http_status": 201/)).toBeVisible();
  expect(screen.getByText('Sample matches filter')).toBeVisible();

  // Switch back to Visual table and verify two-way sync
  await user.click(screen.getByRole('tab', { name: 'Visual' }));
  expect(screen.getByLabelText('Source 2')).toHaveValue('app.http.status');
  expect(screen.getByLabelText('Output name 2')).toHaveValue('http_status');
  expect(screen.getByLabelText('Filter value 1')).toHaveValue('info');

  // Save synced rule
  await user.click(screen.getByRole('button', { name: 'Save draft rule' }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({
    Definition: {
      Parser: 'json',
      Format: {
        Codec: 'JSONL',
        Fields: [
          expect.objectContaining({ Source: 'timestamp', Name: 'ts' }),
          expect.objectContaining({
            Source: 'app.http.status',
            Name: 'http_status',
            Type: 'integer',
          }),
        ],
      },
      Filter: {
        Mode: 'AND',
        Conditions: [
          { Source: 'app.level', Operator: 'equals', Value: 'info' },
        ],
      },
    },
  });
});

test('plain log discovery keeps message separate and mirrors Vector field names and limits', () => {
  const input = `[2026-04-05T12:15:18.456Z] [WARN] 203.0.113.9:80 user=app_a status=500 trace.id=old,trace-id=abc-123 note="hello world" message='deadline exceeded' token=omit`;
  const [event, fallback, long] = parseSamples(
    [input, 'worker started', 'INFO id=42 ' + '界'.repeat(2800)].join('\n'),
    'text'
  ).Samples;
  expect(event.Fields).toMatchObject({
    'app.timestamp': '2026-04-05T12:15:18.456Z',
    'app.client_ip': '203.0.113.9',
    'app.level': 'WARN',
    level: 'WARN',
    'app.user': 'app_a',
    'app.status': '500',
    'app.trace_id': 'abc-123',
    'app.note': 'hello world',
    'app.message': 'deadline exceeded',
    message: input.replace('omit', '[REDACTED]'),
  });
  expect(JSON.stringify(event)).not.toContain('omit');
  expect(fallback.Fields.message).toBe('worker started');
  expect(long.Limited).toBe(true);
  expect(long.Fields['app.id']).toBeUndefined();
  const many = Array.from({ length: 66 }, (_, i) => 'k' + i + '=v');
  const [limited] = parseSamples(many.join(' '), 'text').Samples;
  expect(limited.Fields['app.k63']).toBe('v');
  expect(limited.Fields['app.k64']).toBeUndefined();
});

test('plain text suggests a JSON parser without exposing hidden fields in a second copy', () => {
  const json = '{"message":"hello","status":200}';
  const [record, privateKey, privateAssignment] = parseSamples(
    [json, '{"\\u0074oken":"omit"}', '{"message":"\\u0074oken=omit"}'].join(
      '\n'
    ),
    'text'
  ).Samples;
  expect(record.Parser).toBe('json');
  expect(record.Raw).toBe(json);
  expect(privateKey.Raw).toBeUndefined();
  expect(privateAssignment.Raw).toBeUndefined();
  expect(JSON.stringify([privateKey, privateAssignment])).not.toContain('omit');
});
