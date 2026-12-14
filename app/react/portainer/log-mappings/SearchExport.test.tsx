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
