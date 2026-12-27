import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';

import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';

import { StackProposal } from './StackProposal';
import { TrafficSummary } from './TrafficSummary';
import { TrafficPanel, TrafficView } from './TrafficView';

const base = '/api/endpoints/2/traffic';
function renderPanel() {
  const Panel = withTestQueryProvider(
    withTestRouter(() => <TrafficPanel id={2} />)
  );
  return render(<Panel />);
}

test('requires a fresh compatibility check after changing the target port', async () => {
  const user = userEvent.setup();
  const calls: unknown[] = [];
  server.use(
    http.get(base + '/gateway', () =>
      HttpResponse.json({
        HostID: 'agent',
        Generation: 0,
        Pair: {},
        Applied: {},
        Status: 'Not installed',
      })
    ),
    http.get(base + '/images', () => HttpResponse.json({ Images: [] })),
    http.post(base + '/gateway/actions', async ({ request }) => {
      calls.push(await request.json());
      return HttpResponse.json({
        Pair: { ProxyID: 'sha256:one', APIID: 'sha256:two' },
      });
    })
  );
  renderPanel();
  await user.type(await screen.findByLabelText('LAN IPv4 address'), '10.0.0.8');
  const check = screen.getByRole('button', { name: 'Check compatibility' });
  await user.click(check);
  expect(
    await screen.findByRole('button', { name: 'Install HAProxy' })
  ).toBeEnabled();
  expect(calls).toEqual([
    expect.objectContaining({
      Action: 'preflight',
      HostID: 'agent',
      Generation: 0,
    }),
  ]);
  await user.clear(screen.getByLabelText('HTTP host port'));
  expect(screen.queryByRole('button', { name: 'Install HAProxy' })).toBeNull();
});

test('shows backend degradation independently of configuration sync', async () => {
  server.use(
    http.get(base + '/gateway', () =>
      HttpResponse.json({
        Pair: { Token: 'one', Address: '10.0.0.8', Port: 8080 },
        Status: 'Synced',
        Running: true,
        Sources: [
          {
            ID: '1/1/api',
            StackID: 1,
            Stack: 'shop',
            Service: 'api',
            Replicas: 1,
            Ready: true,
          },
        ],
        Applied: {
          Number: 1,
          Routes: [
            { Source: '1/1/api', Host: 'demo.test', Path: '/', Port: 80 },
          ],
        },
        Health: {
          'demo.test/': { Healthy: 0, Sessions: 0, Total: 10, Errors: 3 },
        },
      })
    )
  );
  renderPanel();
  expect(await screen.findByText('Synced')).toBeVisible();
  expect(screen.getByText(/Degraded.*3 HTTP 5xx/)).toBeVisible();
  await userEvent.setup().click(screen.getByText(/demo\.test\//));
  expect(screen.getByText(/Deployments/)).toBeVisible();
  expect(screen.getByRole('combobox', { name: 'Refresh' })).toHaveValue('30');
});

test('selects a same-stack canary and sends only the certificate identifier', async () => {
  const user = userEvent.setup();
  const source = { Stack: 'shop', StackID: 7, Ready: true, Replicas: 1 };
  const requests: unknown[] = [];
  server.use(
    http.get(base + '/gateway', () =>
      HttpResponse.json({
        HostID: 'docker',
        Generation: 5,
        Pair: { Token: 'gateway', HTTPSPort: 8443 },
        Running: true,
        Status: 'Synced',
        Sources: [
          { ...source, ID: '7/1/web', Service: 'web' },
          { ...source, ID: '7/1/next', Service: 'next' },
          { ...source, ID: '8/1/api', StackID: 8, Service: 'other' },
        ],
        Certificates: [
          {
            ID: 'public-digest',
            Name: 'site.pem',
            Names: ['demo.test'],
            Expires: 1800000000,
            Expiring: true,
          },
        ],
        Applied: { Number: 3, Routes: [] },
      })
    ),
    http.post(base + '/preview', async ({ request }) => {
      requests.push(await request.json());
      return HttpResponse.json({
        Preview: 'bind :8443 ssl',
        Candidate: { Deployments: { '7/1/web': 'abc' } },
      });
    })
  );
  renderPanel();
  await user.click(await screen.findByRole('button', { name: '+ Add route' }));
  await user.type(screen.getByLabelText('Hostname'), 'demo.test');
  const selector = screen.getByLabelText('Canary service');
  expect(selector).not.toHaveTextContent('other');
  await user.selectOptions(selector, '7/1/next');
  await user.click(screen.getByText('Drain primary'));
  expect(screen.getByText('0% primary · 100% canary')).toBeVisible();
  await user.selectOptions(
    screen.getByLabelText('TLS certificate'),
    'public-digest'
  );
  expect(screen.getByText(/Certificate expires/)).toBeVisible();
  await user.click(screen.getByLabelText('Write JSON access logs'));
  await user.click(screen.getByText('Review configuration'));
  expect(await screen.findByText('Apply routes')).toBeVisible();
  expect(requests).toEqual([
    expect.objectContaining({
      Routes: [
        expect.objectContaining({
          Source: '7/1/web',
          Certificate: 'public-digest',
          Redirect: true,
          Canary: '7/1/next',
          CanaryPercent: 100,
          AccessLog: true,
        }),
      ],
    }),
  ]);
  expect(JSON.stringify(requests)).not.toContain('site.pem');
  await user.click(screen.getByText('Drain canary'));
  expect(screen.queryByText('Apply routes')).toBeNull();
});

test('requires an explicit review and confirmation before approving a stack request', async () => {
  const user = userEvent.setup();
  const route = {
    Source: '7/1/web',
    Host: 'demo.test',
    Path: '/',
    Port: 80,
    Limit: 0,
    Window: 10,
    Timeout: 30,
    Methods: '',
    Check: '',
    Allow: '',
    Deny: '',
    Balance: 'roundrobin',
  };
  const writes: unknown[] = [];
  const gateway = {
    HostID: 'docker',
    Generation: 9,
    Pair: { Token: 'gateway' },
    Running: true,
    Status: 'Synced',
    Applied: { Number: 2, Routes: [] },
    Proposals: [{ ID: 'review', Author: 4, StackID: 7, Base: 2, Route: route }],
  };
  server.use(
    http.get(base + '/gateway', () => HttpResponse.json(gateway)),
    http.post(base + '/preview', () =>
      HttpResponse.json({
        Preview: 'validated candidate',
        Candidate: { Routes: [route], Deployments: { '7/1/web': 'commit' } },
      })
    ),
    http.post(base + '/apply', async ({ request }) => {
      writes.push(await request.json());
      return HttpResponse.json(gateway);
    })
  );
  renderPanel();
  await user.click(await screen.findByText('Review request'));
  await user.click(await screen.findByText('Approve and apply'));
  expect(screen.getByLabelText('Hostname')).toBeDisabled();
  expect(writes).toHaveLength(0);
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  await screen.findByText('Operation completed.');
  expect(writes[0]).toMatchObject({
    ProposalID: 'review',
    Deployments: { '7/1/web': 'commit' },
    Generation: 9,
  });
});

test('a stack author submits just a service suggestion and sees its pending status', async () => {
  const user = userEvent.setup();
  const url = '/api/stacks/7/traffic-proposals';
  const changes: unknown[] = [];
  server.use(
    http.get(url, () =>
      HttpResponse.json({
        Services: ['web'],
        Pending: changes.map((Route) => ({ ID: 'review', Route })),
      })
    ),
    http.post(url, async ({ request }) => {
      changes.push(await request.json());
      return HttpResponse.json({});
    })
  );
  const Panel = withTestQueryProvider(() => <StackProposal stackId={7} />);
  render(<Panel />);
  await user.selectOptions(await screen.findByLabelText('Service'), 'web');
  await user.type(screen.getByLabelText('Hostname'), 'shop.test');
  await user.click(screen.getByRole('button', { name: 'Submit for review' }));
  expect(await screen.findByText(/Awaiting review · shop\.test/)).toBeVisible();
  expect(changes).toEqual([
    { Service: 'web', Host: 'shop.test', Path: '/', Port: 8080 },
  ]);
  expect(screen.queryByText('Apply routes')).toBeNull();
});

test.each(['Synced', 'Unknown'])(
  'dashboard shows only verified counters when the gateway is %s',
  async (Status) => {
    server.use(
      http.get(base + '/summary', () =>
        HttpResponse.json({
          Installed: true,
          Status,
          Routes: 2,
          Degraded: 1,
          Sessions: 4,
          Errors: 9,
        })
      )
    );
    const Panel = withTestQueryProvider(
      withTestRouter(() => <TrafficSummary id={2} />)
    );
    render(<Panel />);
    expect(await screen.findByText('HAProxy · ' + Status)).toBeVisible();
    expect(screen.getByText('2 active routes')).toBeVisible();
    const expected = Status === 'Synced' ? 1 : 0;
    expect(screen.queryAllByText('1 degraded')).toHaveLength(expected);
    expect(screen.queryAllByText('9 HTTP 5xx')).toHaveLength(expected);
  }
);

test('checks the selected host mount and literal .env values again after a change', async () => {
  const user = userEvent.setup();
  const requests: unknown[] = [];
  server.use(
    http.get(base + '/gateway', () =>
      HttpResponse.json({
        HostID: 'agent',
        Generation: 0,
        Pair: {},
        Applied: {},
        Status: 'Not installed',
      })
    ),
    http.get(base + '/images', () => HttpResponse.json({ Images: [] })),
    http.get('/api/endpoints/2/docker/networks', () => HttpResponse.json([])),
    http.get('/api/endpoints/2/docker/volumes', () =>
      HttpResponse.json({ Volumes: [] })
    ),
    http.post(base + '/gateway/actions', async ({ request }) => {
      requests.push(await request.json());
      return HttpResponse.json({
        Pair: { ProxyID: 'sha256:one', APIID: 'sha256:two' },
      });
    })
  );
  renderPanel();
  await user.type(await screen.findByLabelText('LAN IPv4 address'), '10.0.0.8');
  await user.click(screen.getByText('Container settings'));
  await user.click(screen.getByText('+ Add mount'));
  await user.selectOptions(screen.getByLabelText('Mount type'), 'bind');
  const check = screen.getByRole('button', { name: 'Check compatibility' });
  expect(check).toBeDisabled();
  await user.type(screen.getByLabelText('Host path'), '/srv/app');
  await user.type(screen.getByLabelText('Container path'), '/mnt/app');
  const content = '# gateway\r\nAPP_NAME=a=b\r\nREGION=$ZONE\r\n';
  const file = new File([content], '.env');
  Object.defineProperty(file, 'text', { value: async () => content });
  await user.upload(screen.getByLabelText('Import .env'), file);
  await screen.findByDisplayValue('APP_NAME');
  await user.click(check);
  expect(
    await screen.findByRole('button', { name: 'Install HAProxy' })
  ).toBeEnabled();
  expect(requests).toMatchObject([
    {
      Action: 'preflight',
      Gateway: {
        Runtime: {
          Mounts: [
            {
              Type: 'bind',
              Source: '/srv/app',
              Target: '/mnt/app',
              ReadOnly: true,
            },
          ],
          Env: [
            { Name: 'APP_NAME', Value: 'a=b' },
            { Name: 'REGION', Value: '$ZONE' },
          ],
        },
      },
    },
  ]);
  await user.click(screen.getByLabelText('Read-only'));
  expect(screen.queryByRole('button', { name: 'Install HAProxy' })).toBeNull();
});

test('clears stale preflight receipt and proposal preview after failed actions', async () => {
  const user = userEvent.setup();
  let preflightCount = 0;
  server.use(
    http.get(base + '/gateway', () =>
      HttpResponse.json({
        HostID: 'agent',
        Generation: 0,
        Pair: {},
        Applied: {},
        Status: 'Not installed',
      })
    ),
    http.get(base + '/images', () => HttpResponse.json({ Images: [] })),
    http.get('/api/endpoints/2/docker/networks', () => HttpResponse.json([])),
    http.get('/api/endpoints/2/docker/volumes', () =>
      HttpResponse.json({ Volumes: [] })
    ),
    http.post(base + '/gateway/actions', () => {
      preflightCount += 1;
      if (preflightCount === 1) {
        return HttpResponse.json({
          Pair: { ProxyID: 'sha256:one', APIID: 'sha256:two' },
        });
      }
      return HttpResponse.json(
        { message: 'incompatible image pair' },
        { status: 400 }
      );
    })
  );
  const { unmount } = renderPanel();
  await user.type(await screen.findByLabelText('LAN IPv4 address'), '10.0.0.8');
  await user.click(screen.getByRole('button', { name: 'Check compatibility' }));
  expect(
    await screen.findByRole('button', { name: 'Install HAProxy' })
  ).toBeEnabled();
  await user.click(screen.getByRole('button', { name: 'Check compatibility' }));
  expect(
    await screen.findByText('incompatible image pair')
  ).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Install HAProxy' })).toBeNull();
  unmount();

  const route = {
    Host: 'shop.test',
    Path: '/',
    Source: '7/1/web',
    Port: 8080,
    Balance: 'roundrobin',
    Timeout: 30,
    Window: 10,
  };
  const gateway = {
    HostID: 'agent',
    Generation: 9,
    Status: 'Synced',
    Running: true,
    Pair: { Token: 't', Address: '10.0.0.8', Port: 8080 },
    Applied: { Number: 3, Routes: [] },
    Sources: [
      { ID: '7/1/web', Stack: 'shop', StackID: 7, Service: 'web', Ready: true },
    ],
    Proposals: [
      {
        ID: 'review-err',
        StackID: 7,
        Author: 11,
        Base: 3,
        Commit: 'commit123456',
        Route: route,
      },
    ],
  };
  server.use(
    http.get(base + '/gateway', () => HttpResponse.json(gateway)),
    http.post(base + '/preview', () =>
      HttpResponse.json({
        Preview: 'frontend ingress',
        Candidate: { Routes: [route], Deployments: { '7/1/web': 'commit' } },
      })
    ),
    http.post(base + '/apply', () =>
      HttpResponse.json({ message: 'apply rejected' }, { status: 409 })
    )
  );
  renderPanel();
  await user.click(await screen.findByText('Review request'));
  await user.click(await screen.findByText('Approve and apply'));
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  expect(await screen.findByText('apply rejected')).toBeVisible();
  expect(
    screen.getByRole('button', { name: 'Review request' })
  ).toBeEnabled();
});

test('TrafficView excludes remote TCP Docker endpoints and keeps Local Unix and Agent targets', async () => {
  server.use(
    http.get('/api/endpoints', () =>
      HttpResponse.json([
        { Id: 1, Name: 'Local', Type: 1, URL: 'unix:///var/run/docker.sock' },
        { Id: 2, Name: 'RemoteTCP', Type: 1, URL: 'tcp://10.0.0.5:2375' },
        { Id: 3, Name: 'Agent', Type: 2, URL: 'tcp://10.0.0.6:9001' },
        { Id: 4, Name: 'Edge', Type: 4, URL: '' },
      ])
    )
  );
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(() => <TrafficView />))
  );
  render(<View />);
  expect(
    await screen.findByRole('option', { name: 'Local · Local' })
  ).toBeInTheDocument();
  expect(
    screen.getByRole('option', { name: 'Agent · Agent' })
  ).toBeInTheDocument();
  expect(screen.queryByRole('option', { name: /RemoteTCP/ })).toBeNull();
  expect(screen.queryByRole('option', { name: /Edge/ })).toBeNull();
});

test('supports selecting host network mode and outbound DNS servers during gateway install', async () => {
  const user = userEvent.setup();
  const calls: unknown[] = [];
  server.use(
    http.get(base + '/gateway', () =>
      HttpResponse.json({
        HostID: 'host-1',
        Generation: 0,
        Pair: {},
        Applied: {},
        Status: 'Not installed',
      })
    ),
    http.get(base + '/images', () => HttpResponse.json({ Images: [] })),
    http.get('/api/endpoints/2/docker/networks', () => HttpResponse.json([])),
    http.get('/api/endpoints/2/docker/volumes', () =>
      HttpResponse.json({ Volumes: [] })
    ),
    http.post(base + '/gateway/actions', async ({ request }) => {
      calls.push(await request.json());
      return HttpResponse.json({
        Pair: {
          NetworkMode: 'host',
          DNSServers: '8.8.8.8:53',
          ProxyID: 'sha256:one',
          APIID: 'sha256:two',
        },
      });
    })
  );

  renderPanel();
  await user.selectOptions(await screen.findByLabelText('Network mode'), 'host');
  await user.type(screen.getByLabelText('LAN IPv4 address'), '0.0.0.0');
  await user.type(
    screen.getByLabelText('Outbound DNS servers (optional)'),
    '8.8.8.8:53'
  );
  await user.click(screen.getByText('Container settings'));
  expect(screen.getByLabelText('Docker network')).toBeDisabled();

  await user.click(screen.getByRole('button', { name: 'Check compatibility' }));
  expect(
    await screen.findByRole('button', { name: 'Install HAProxy' })
  ).toBeEnabled();
  expect(calls).toEqual([
    expect.objectContaining({
      Action: 'preflight',
      Gateway: expect.objectContaining({
        NetworkMode: 'host',
        Address: '0.0.0.0',
        DNSServers: '8.8.8.8:53',
      }),
    }),
  ]);
});

test('configures Inbound -> Outbound TLS-SNI and TCP proxies in host mode and generates extra_hosts snippet', async () => {
  const user = userEvent.setup();
  const previews: unknown[] = [];
  server.use(
    http.get(base + '/gateway', () =>
      HttpResponse.json({
        HostID: 'host-1',
        Generation: 4,
        Status: 'Synced',
        Running: true,
        Pair: {
          Token: 'gw-host',
          NetworkMode: 'host',
          DNSServers: '1.1.1.1:53',
          Address: '0.0.0.0',
          Port: 80,
          HTTPSPort: 0,
        },
        Applied: {
          Number: 1,
          Routes: [],
          Proxies: [
            {
              ID: 'existing-sni',
              Name: 'Partner Existing',
              Kind: 'tls_sni',
              ListenPort: 443,
              Host: 'existing.partner.com',
              Targets: [
                { Address: 'existing.partner.com', Port: 443, Check: true },
              ],
            },
          ],
        },
        ProxyHealth: {
          'existing-sni': { Healthy: 1, Sessions: 2, Total: 19, Errors: 0 },
        },
      })
    ),
    http.post(base + '/preview', async ({ request }) => {
      previews.push(await request.json());
      return HttpResponse.json({
        Preview: 'frontend fe_px_sni_443\n  mode tcp',
        Candidate: { Deployments: {} },
      });
    })
  );

  renderPanel();
  expect(await screen.findByText('Host network')).toBeVisible();
  expect(screen.getByText(/1 healthy · 2 active · 19 total/)).toBeVisible();
  expect(screen.getByText(/"existing\.partner\.com:host-gateway"/)).toBeVisible();
  expect(screen.getByRole('button', { name: '+ Add route' })).toBeDisabled();

  await user.click(screen.getByRole('button', { name: '+ Add proxy rule' }));
  const sniInputs = screen.getAllByLabelText('TLS SNI hostname');
  await user.type(sniInputs[1], 'api.partner.com');
  const targetInputs = screen.getAllByLabelText('Target IP or domain');
  await user.type(targetInputs[1], 'api.partner.com');

  expect(screen.getByText(/"api\.partner\.com:host-gateway"/)).toBeVisible();

  await user.click(screen.getByRole('button', { name: 'Review configuration' }));
  expect(await screen.findByRole('button', { name: 'Apply routes' })).toBeVisible();
  expect(previews).toEqual([
    expect.objectContaining({
      Proxies: expect.arrayContaining([
        expect.objectContaining({
          Kind: 'tls_sni',
          ListenPort: 443,
          Host: 'api.partner.com',
          Targets: [
            expect.objectContaining({
              Address: 'api.partner.com',
              Port: 443,
              Check: true,
            }),
          ],
        }),
      ]),
    }),
  ]);
});

test('keeps focus while editing Rule ID, generates unique IDs after delete, and warns on loopback/non-standard ports', async () => {
  const user = userEvent.setup();
  server.use(
    http.get(base + '/gateway', () =>
      HttpResponse.json({
        HostID: 'host-1',
        Generation: 2,
        Status: 'Synced',
        Running: true,
        Pair: {
          Token: 'gw-host',
          NetworkMode: 'host',
          Address: '0.0.0.0',
          Port: 8080,
          HTTPSPort: 0,
        },
        Applied: { Number: 1, Routes: [], Proxies: [] },
      })
    )
  );

  renderPanel();
  const addBtn = await screen.findByRole('button', {
    name: '+ Add proxy rule',
  });
  await user.click(addBtn);
  await user.click(addBtn);

  // Deleting first rule (proxy-1) and adding again must not collide with proxy-2.
  const removeButtons = screen.getAllByRole('button', {
    name: 'Remove proxy rule',
  });
  await user.click(removeButtons[0]);
  await user.click(addBtn);

  const idInputs = screen.getAllByLabelText('Rule ID');
  expect(idInputs.map((el) => (el as HTMLInputElement).value)).toEqual([
    'proxy-2',
    'proxy-1',
  ]);

  // Typing multiple characters in Rule ID must retain focus without remounting.
  await user.click(idInputs[0]);
  await user.type(idInputs[0], '-abc');
  expect(document.activeElement).toBe(idInputs[0]);
  expect((idInputs[0] as HTMLInputElement).value).toBe('proxy-2-abc');

  // Loopback ListenAddress is omitted from extra_hosts with alert; non-standard port warns caller.
  const addrInputs = screen.getAllByLabelText('Listen address');
  const sniInputs = screen.getAllByLabelText('TLS SNI hostname');
  const portInputs = screen.getAllByLabelText('Listen port');
  await user.type(addrInputs[0], '127.0.0.1');
  await user.type(sniInputs[0], 'local.test');
  await user.type(sniInputs[1], 'custom.test');
  await user.clear(portInputs[1]);
  await user.type(portInputs[1], '8443');

  expect(screen.getByText(/Omitted from/)).toBeVisible();
  expect(screen.getByText(/https:\/\/custom\.test:8443/)).toBeVisible();
});

test('gates route proposals while proxies are edited and honors empty DraftProxies on Load saved draft', async () => {
  const user = userEvent.setup();
  const route = {
    Source: '7/1/web',
    Host: 'demo.test',
    Path: '/',
    Port: 80,
    Limit: 0,
    Window: 10,
    Timeout: 30,
    Methods: '',
    Check: '',
    Allow: '',
    Deny: '',
    Balance: 'roundrobin',
  };
  server.use(
    http.get(base + '/gateway', () =>
      HttpResponse.json({
        HostID: 'docker',
        Generation: 3,
        Status: 'Synced',
        Running: true,
        Pair: { Token: 'gw', Address: '10.0.0.8', Port: 8080, HTTPSPort: 0 },
        Applied: {
          Number: 2,
          Routes: [route],
          Proxies: [
            {
              ID: 'p1',
              Kind: 'http_shared',
              Host: 'ext.test',
              Path: '/',
              Targets: [{ Address: 'ext.test', Port: 443, SSL: true }],
            },
          ],
        },
        Draft: [route],
        DraftProxies: [],
        Proposals: [
          { ID: 'prop-1', Author: 4, StackID: 7, Base: 2, Route: route },
        ],
      })
    )
  );

  renderPanel();
  expect(
    await screen.findByRole('button', { name: 'Review request' })
  ).toBeEnabled();

  // Adding a proxy rule disables proposal actions so unsaved proxy edits are never silently wiped.
  await user.click(screen.getByRole('button', { name: '+ Add proxy rule' }));
  expect(
    screen.getByRole('button', { name: 'Review request' })
  ).toBeDisabled();
  expect(screen.getByRole('button', { name: 'Reject' })).toBeDisabled();

  // Loading saved draft with DraftProxies: [] clears proxies cleanly instead of falling back to Applied.Proxies.
  await user.click(screen.getByRole('button', { name: 'Load saved draft' }));
  expect(
    screen.getByText(/No inbound\/outbound proxy rules configured/)
  ).toBeVisible();
});

test('forgets the gateway of a lost Docker host only after confirmation', async () => {
  const user = userEvent.setup();
  const calls: unknown[] = [];
  server.use(
    http.get(base + '/gateway', () => {
      // The lost host stays unreachable once its record is gone.
      if (calls.length)
        return HttpResponse.json(
          { message: 'Docker host unavailable' },
          { status: 409 }
        );
      return HttpResponse.json({
        HostID: 'old-host',
        Generation: 4,
        Pair: {},
        Applied: {},
        Status: 'Unknown',
        Forgettable: true,
      });
    }),
    http.get(base + '/images', () => HttpResponse.json({ Images: [] })),
    http.post(base + '/gateway/actions', async ({ request }) => {
      calls.push(await request.json());
      return HttpResponse.json({ Pair: {}, Applied: {} });
    })
  );
  renderPanel();
  await user.click(
    await screen.findByRole('button', { name: 'Forget gateway record' })
  );
  expect(calls).toEqual([]);
  expect(screen.getByText(/Docker host old-host/)).toBeVisible();
  await user.click(screen.getByRole('button', { name: 'Confirm' }));
  expect(calls).toEqual([
    expect.objectContaining({
      Action: 'forget',
      HostID: 'old-host',
      Generation: 4,
    }),
  ]);
  expect(
    screen.queryByRole('button', { name: 'Forget gateway record' })
  ).toBeNull();
});
