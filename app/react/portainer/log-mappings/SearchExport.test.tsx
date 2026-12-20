import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { vi } from 'vitest';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { SearchExport } from './SearchExport';
import { Config, Source } from './format';

const config: Config = {
  Version: 5,
  Rules: [],
  Templates: [],
  Destinations: [],
};
const source: Source = {
  ID: 'stack/7/20',
  StackID: 7,
  Name: 'Payments',
  Services: ['api', 'worker'],
  Containers: [],
  GrafanaURL: 'https://grafana.example/d/app?var-stack=7',
};
function setup(global: boolean, settings = config) {
  const saved = vi.fn();
  const env = {
    ID: 3,
    Name: 'test',
    Global: global,
    Offline: false,
    Config: config,
    Sources: [source],
    Search: { Name: 'Loki', Binding: 'approved' },
  };
  const Panel = withTestQueryProvider(() => (
    <SearchExport env={env} source={source} config={settings} saved={saved} />
  ));
  render(<Panel />);
  return saved;
}
test('scoped viewers get the approved dashboard link without controls for starting exports', () => {
  setup(false);
  expect(screen.getByRole('link', { name: 'Open in Grafana' })).toHaveAttribute(
    'href',
    source.GrafanaURL
  );
  expect(screen.queryByText('Start sending to Loki')).not.toBeInTheDocument();
});
test('administrator starts only the selected service on the approved target', async () => {
  const requests: unknown[] = [];
  server.use(
    http.put('/api/stacks/log-mappings', async ({ request }) => {
      expect(new URL(request.url).searchParams.get('environmentId')).toBe('3');
      requests.push(await request.json());
      return HttpResponse.json({ ...config, Version: 6 });
    })
  );
  const saved = setup(true);
  const user = userEvent.setup();
  await user.selectOptions(screen.getByLabelText('Search scope'), 'api');
  await user.click(
    screen.getByRole('button', { name: 'Start sending to Loki' })
  );
  await waitFor(() => expect(saved).toHaveBeenCalled());
  expect(requests).toEqual([
    {
      Action: 'start-search',
      Binding: 'approved',
      Version: 5,
      SourceID: source.ID,
      Definition: { Service: 'api', Parser: 'auto' },
    },
  ]);
});

test('copies a service archive filter without altering the archive', async () => {
  const saved = setup(true, {
    ...config,
    Destinations: [{ ID: 'h', Name: 'Host', Kind: 'Host' }],
    Rules: [
      {
        ID: 'archive',
        SourceID: source.ID,
        SourceName: source.Name,
        Version: 1,
        Previous: null,
        Definition: {
          Parser: 'postgres',
          Service: 'api',
          Stream: 'stdout',
          DestinationID: 'h',
          TemplateID: 'postgres',
          Path: 'db',
          Format: { Codec: 'JSONL', Separator: ',', Fields: [] },
          Filter: {
            Mode: 'AND',
            Conditions: [
              { Source: 'app.user', Operator: 'equals', Value: 'app_a' },
            ],
          },
        },
      },
    ],
  });
  const user = userEvent.setup();
  let data: unknown;
  server.use(
    http.put('/api/stacks/log-mappings', async ({ request }) => {
      data = await request.json();
      return HttpResponse.json(config);
    })
  );
  expect(screen.queryByText(/Copy filter/)).not.toBeInTheDocument();
  await user.selectOptions(screen.getByLabelText('Search scope'), 'api');
  await user.click(screen.getByText(/Copy filter/));
  expect(screen.getByLabelText('Loki input')).toHaveValue('postgres');
  expect(screen.getByLabelText('Filter value 1')).toHaveValue('app_a');
  await user.click(screen.getByText('Add condition'));
  const start = screen.getByText('Start sending to Loki');
  expect(start).toBeDisabled();
  await user.type(screen.getByLabelText('Filter value 2'), 'app-a');
  await user.click(start);
  await waitFor(() => expect(saved).toHaveBeenCalled());
  expect(data).toMatchObject({
    Action: 'start-search',
    Definition: {
      Service: 'api',
      Parser: 'postgres',
      Filter: {
        Mode: 'AND',
        Conditions: [
          { Source: 'app.user', Value: 'app_a' },
          { Source: 'app.application_name', Value: 'app-a' },
        ],
      },
    },
  });
});

test('targets only the approved Elasticsearch binding alongside Loki', async () => {
  const requests: unknown[] = [];
  server.use(
    http.put('/api/stacks/log-mappings', async ({ request }) => {
      requests.push(await request.json());
      return HttpResponse.json({ ...config, Version: 6 });
    })
  );
  const env = {
    ID: 3,
    Name: 'test',
    Global: true,
    Managed: true,
    Offline: false,
    Config: config,
    Sources: [source],
    Search: { Name: 'Loki', Binding: 'loki' },
    Elasticsearch: { Name: 'Orders', Binding: 'es' },
  };
  const saved = vi.fn();
  const Panel = withTestQueryProvider(() => (
    <SearchExport env={env} config={config} source={source} saved={saved} />
  ));
  render(<Panel />);
  const user = userEvent.setup();
  expect(screen.getAllByText('Open in Grafana')).toHaveLength(1);
  await user.selectOptions(screen.getByLabelText('Elasticsearch scope'), 'api');
  await user.selectOptions(
    screen.getByLabelText('Elasticsearch input'),
    'postgres'
  );
  await user.click(
    screen.getByRole('button', { name: 'Start sending to Elasticsearch' })
  );
  await waitFor(() => expect(saved).toHaveBeenCalled());
  expect(requests).toEqual([
    {
      Version: 5,
      SourceID: source.ID,
      Action: 'start-search',
      Kind: 'Elasticsearch',
      Binding: 'es',
      Definition: { Service: 'api', Parser: 'postgres' },
    },
  ]);
  expect(screen.getByLabelText('Loki input')).toHaveValue('auto');
});

const apiOne = { Name: 'api-1', ID: 'a'.repeat(64), Service: 'api' };
const apiTwo = { Name: 'api-2', ID: 'b'.repeat(64), Service: 'api' };
const worker = { Name: 'worker-1', ID: 'c'.repeat(64), Service: 'worker' };
const stack = { ...source, Containers: [apiOne, apiTwo, worker] };

function setupElastic(settings = config, target = stack, initialId?: string) {
  const saved = vi.fn();
  const env = {
    ID: 3,
    Name: 'test',
    Global: true,
    Managed: true,
    Offline: false,
    Config: settings,
    Sources: [target],
    Elasticsearch: { Name: 'Orders', Binding: 'es' },
  };
  const writes: unknown[] = [];
  server.use(
    http.put('/api/stacks/log-mappings', async ({ request }) => {
      writes.push(await request.json());
      return HttpResponse.json({ ...config, Version: 6 });
    })
  );
  const Panel = withTestQueryProvider(() => (
    <SearchExport
      env={env}
      config={settings}
      source={target}
      initialId={initialId}
      pendingStop={false}
      saved={saved}
    />
  ));
  render(<Panel />);
  return {
    saved,
    writes,
    user: userEvent.setup(),
    start: screen.getByRole('button', {
      name: 'Start sending to Elasticsearch',
    }),
    preview: () =>
      document.querySelector('[data-cy="elasticsearch-preview"]')
        ?.textContent ?? '',
  };
}

test('sends only selected container IDs and the mapping, matching typed sample output', async () => {
  const { user, writes, start, preview, saved } = setupElastic();
  const reads: unknown[] = [];
  server.use(
    http.post('/api/stacks/log-mappings/sample', async ({ request }) => {
      reads.push(await request.json());
      return HttpResponse.json({
        Samples: [
          {
            Parser: 'text',
            Fields: {
              'app.order': '1042',
              'app.status': '201',
              level: 'INFO',
              message: 'INFO checkout order=1042 status=201',
              timestamp: '2026-12-20T12:03:21Z',
              service: 'api',
              container_name: apiTwo.Name,
              container_id: apiTwo.ID,
              stream: 'stdout',
            },
          },
        ],
      });
    })
  );
  await user.selectOptions(screen.getByLabelText('Elasticsearch scope'), 'api');
  await user.selectOptions(
    screen.getByLabelText('Elasticsearch containers'),
    'selected'
  );
  expect(start).toBeDisabled();
  expect(screen.queryByLabelText(/worker-1/)).toBeNull();
  await user.click(screen.getByLabelText(/api-2/));
  await user.selectOptions(
    screen.getByLabelText('Elasticsearch input'),
    'text'
  );
  expect(screen.getByLabelText('Elasticsearch document')).toHaveValue('custom');
  expect(screen.getByLabelText('Elasticsearch Sample container')).toHaveValue(
    apiTwo.ID
  );
  expect(screen.queryByRole('option', { name: /api-1/ })).toBeNull();
  await user.click(
    screen.getByRole('button', { name: 'Elasticsearch Read recent logs' })
  );
  await user.click(
    await screen.findByRole('button', { name: 'Elasticsearch Add app.order' })
  );
  expect(reads).toEqual([
    {
      SourceID: source.ID,
      ContainerID: apiTwo.ID,
      Stream: 'both',
      Parser: 'text',
    },
  ]);
  const name = screen.getByLabelText('Elasticsearch Output name 2');
  await user.clear(name);
  await user.type(name, 'order_id');
  await user.selectOptions(
    screen.getByLabelText('Elasticsearch Type 2'),
    'integer'
  );
  expect(JSON.parse(preview())).toEqual({
    '@timestamp': '2026-12-20T12:03:21Z',
    environment_id: 3,
    stack_id: 7,
    service: 'api',
    stream: 'stdout',
    container_name: apiTwo.Name,
    container_id: apiTwo.ID,
    level: 'INFO',
    order_id: 1042,
  });
  await user.click(
    screen.getByRole('button', { name: 'Elasticsearch Add condition' })
  );
  expect(start).toBeDisabled();
  await user.type(
    screen.getByLabelText('Elasticsearch Filter field 1'),
    'app.status'
  );
  await user.type(screen.getByLabelText('Elasticsearch Filter value 1'), '201');
  expect(screen.getByText('Sample matches filter')).toBeVisible();
  await user.click(start);
  await waitFor(() => expect(saved).toHaveBeenCalled());
  expect(writes).toEqual([
    {
      Action: 'start-search',
      Kind: 'Elasticsearch',
      Binding: 'es',
      Version: 5,
      SourceID: source.ID,
      Definition: {
        Service: 'api',
        ContainerIDs: [apiTwo.ID],
        Parser: 'text',
        Filter: {
          Mode: 'AND',
          Conditions: [
            { Source: 'app.status', Operator: 'equals', Value: '201' },
          ],
        },
        Format: {
          Codec: 'JSONL',
          Separator: ',',
          Fields: [
            {
              Source: 'level',
              Name: 'level',
              Type: 'string',
              Default: '',
              Enabled: true,
            },
            {
              Source: 'app.order',
              Name: 'order_id',
              Type: 'integer',
              Default: '',
              Enabled: true,
            },
          ],
        },
      },
    },
  ]);
});

test('rejects reserved Elasticsearch outputs and raw config codec changes on standalone containers', async () => {
  const { user, start, preview } = setupElastic(config, {
    ...stack,
    ID: 'container/' + apiOne.ID,
    Name: apiOne.Name,
    StackID: 0,
    Services: [],
    Containers: [apiOne],
  });
  expect(screen.queryByLabelText('Elasticsearch containers')).toBeNull();
  await user.selectOptions(
    screen.getByLabelText('Elasticsearch input'),
    'json'
  );
  await user.selectOptions(
    screen.getByLabelText('Elasticsearch document'),
    'custom'
  );
  await user.click(
    screen.getByRole('button', { name: 'Elasticsearch Paste logs' })
  );
  await user.click(screen.getByLabelText('Elasticsearch Sample JSON'));
  await user.paste(
    '{"level":"warn","http":{"status":409},"message":"private"}'
  );
  await user.click(
    screen.getByRole('button', { name: 'Elasticsearch Add app.http.status' })
  );
  expect(JSON.parse(preview())).toMatchObject({
    stack_id: 0,
    service: 'standalone',
    level: 'warn',
    status: 409,
  });
  expect(preview()).not.toContain('private');
  const name = screen.getByLabelText('Elasticsearch Output name 2');
  await user.clear(name);
  await user.type(name, 'container_id');
  expect(start).toBeDisabled();
  expect(screen.getByText(/reserved for Elasticsearch/)).toBeVisible();
  await user.clear(name);
  await user.type(name, 'status');
  await user.click(
    screen.getByRole('tab', { name: 'Elasticsearch Raw config' })
  );
  const raw = screen.getByLabelText(
    'Elasticsearch Raw mapping config (JSON)'
  ) as HTMLTextAreaElement;
  const valid = raw.value;
  await user.clear(raw);
  await user.paste(valid.replace('JSONL', 'CSV'));
  expect(start).toBeDisabled();
  expect(
    screen.getByText(/Elasticsearch documents require JSONL/)
  ).toBeVisible();
  await user.clear(raw);
  await user.paste(valid);
  expect(start).toBeEnabled();
});

test('stopped exports keep their pinned IDs and require reselection for replaced replicas', async () => {
  const old = 'e'.repeat(64);
  const { user, start } = setupElastic({
    ...config,
    SearchBindings: { dest: 'es' },
    Destinations: [{ ID: 'dest', Kind: 'Elasticsearch', Name: 'Orders' }],
    Rules: [
      {
        ID: 'saved',
        SourceID: source.ID,
        SourceName: source.Name,
        Version: 1,
        Previous: null,
        Definition: {
          Service: 'api',
          DestinationID: 'dest',
          Stream: 'both',
          Parser: 'access',
          ContainerIDs: [old],
          Path: '',
          TemplateID: 'elasticsearch',
          Format: {
            Codec: 'JSONL',
            Separator: ',',
            Fields: [
              {
                Source: 'app.status',
                Name: 'code',
                Type: 'integer',
                Default: '',
                Enabled: true,
              },
            ],
          },
        },
      },
    ],
  });
  expect(screen.getByLabelText('Elasticsearch scope')).toHaveValue('api');
  expect(screen.getByLabelText('Elasticsearch document')).toHaveValue('custom');
  expect(screen.getByLabelText('Elasticsearch Output name 1')).toHaveValue(
    'code'
  );
  expect(start).toBeDisabled();
  await user.click(screen.getByRole('checkbox', { name: /Unavailable/ }));
  expect(start).toBeDisabled();
  await user.click(screen.getByLabelText(/api-1/));
  expect(start).toBeEnabled();
});

test('copies archive fields and conditions into an independent Elasticsearch document', async () => {
  const { user, start, preview } = setupElastic({
    ...config,
    Destinations: [{ ID: 'host', Name: 'local', Kind: 'Host' }],
    Rules: [
      {
        ID: 'archive',
        SourceID: source.ID,
        SourceName: source.Name,
        Version: 1,
        Previous: null,
        Definition: {
          Service: 'api',
          DestinationID: 'host',
          Stream: 'both',
          Parser: 'access',
          Path: 'access',
          TemplateID: 'access',
          Format: {
            Codec: 'CSV',
            Separator: ';',
            Fields: [
              {
                Source: 'app.status',
                Name: 'status_code',
                Type: 'integer',
                Default: '',
                Enabled: true,
              },
            ],
          },
          Filter: {
            Mode: 'AND',
            Conditions: [
              { Source: 'app.status', Operator: 'equals', Value: '200' },
            ],
          },
        },
      },
    ],
  });
  await user.selectOptions(screen.getByLabelText('Elasticsearch scope'), 'api');
  await user.selectOptions(
    screen.getByLabelText('Elasticsearch document'),
    'custom'
  );
  await user.click(screen.getByText(/Copy mapping and filter/));
  expect(screen.getByLabelText('Elasticsearch input')).toHaveValue('access');
  expect(JSON.parse(preview())).toMatchObject({ status_code: 200 });
  const filter = screen.getByLabelText('Elasticsearch Filter value 1');
  await user.clear(filter);
  await user.type(filter, '404');
  expect(preview()).toBe('No output');
  expect(start).toBeEnabled();
});
