import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { suppressConsoleLogs } from '@/setup-tests/suppress-console';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { createMockEnvironment } from '@/react-tools/test-mocks';
import { EnvironmentType } from '@/react/portainer/environments/types';

import { RemoteBrowserPanel, testedBrowserImage } from './RemoteBrowserPanel';
import { imageReferences } from './useBrowserImages';

const local = createMockEnvironment({
  Id: 1,
  Name: 'local',
  Type: EnvironmentType.Docker,
  URL: 'unix:///var/run/docker.sock',
});
const remote = createMockEnvironment({
  Id: 2,
  Name: 'remote',
  Type: EnvironmentType.AgentOnDocker,
});

const stock = {
  Id: 'sha256:stock',
  RepoTags: ['jlesage/firefox-esr:v26.12.2'],
  RepoDigests: ['jlesage/firefox-esr@sha256:aaa'],
  Labels: {
    'org.label-schema.name': 'firefox-esr',
    'org.label-schema.vcs-url': 'https://github.com/jlesage/docker-firefox-esr',
  },
};
const legacy = {
  ...stock,
  Id: 'sha256:legacy',
  RepoTags: ['portainer-agent:firefox'],
  Labels: { ...stock.Labels, 'io.portainer.browser.runtime': 'firefox-esr-v1' },
};
const agent = {
  ...stock,
  Id: 'sha256:agent',
  RepoTags: ['portainer-agent:latest'],
  Labels: { ...stock.Labels, 'io.portainer.agent': 'true' },
};

function setup({
  saved = '',
  enabled = false,
  images = [stock, legacy, agent],
  environments = [local],
} = {}) {
  let current = saved;
  const updates: unknown[] = [];
  const filters: string[] = [];
  server.use(
    http.get('/api/settings', () =>
      HttpResponse.json(current ? { RemoteBrowserImage: current } : {})
    ),
    http.get('/api/system/status', () =>
      HttpResponse.json(enabled ? { RemoteBrowserEnabled: true } : {})
    ),
    http.get('/api/endpoints', () =>
      HttpResponse.json(environments, {
        headers: { 'x-total-count': String(environments.length) },
      })
    ),
    http.get('/api/endpoints/1/docker/images/json', ({ request }) => {
      const filter = new URL(request.url).searchParams.get('filters') || '';
      filters.push(filter);
      return HttpResponse.json(images);
    }),
    http.get(/\/api\/endpoints\/\d+\/docker\/images\/.+\/json$/, () =>
      HttpResponse.json({
        Id: stock.Id,
        Config: { Labels: stock.Labels, Volumes: { '/config': {} } },
      })
    ),
    http.put('/api/settings', async ({ request }) => {
      const body = (await request.json()) as { RemoteBrowserImage: string };
      current = body.RemoteBrowserImage;
      updates.push(body);
      return HttpResponse.json(body);
    })
  );
  const Panel = withTestQueryProvider(
    withTestRouter(RemoteBrowserPanel, {
      stateConfig: [
        { name: 'docker', url: '/:endpointId/docker' },
        { name: 'docker.images', url: '/images' },
      ],
    })
  );
  const { unmount } = render(<Panel />);
  return { updates, filters, unmount };
}

async function openImages() {
  const select = await screen.findByLabelText('Browser image');
  fireEvent.keyDown(select, { key: 'ArrowDown' });
}

async function selectImage(name: string) {
  await openImages();
  fireEvent.click(await screen.findByRole('option', { name }));
  await waitFor(() => expect(save()).toBeEnabled());
}

async function selectRemote() {
  const environment = await screen.findByLabelText('Images from environment');
  fireEvent.keyDown(environment, { key: 'ArrowDown' });
  fireEvent.click(await screen.findByRole('option', { name: 'remote' }));
}

function save() {
  return screen.getByRole('button', { name: 'Save remote browser settings' });
}

test('queries only Firefox ESR and excludes images with Agent or legacy runtime labels', async () => {
  const { updates, filters } = setup();
  await openImages();
  const option = await screen.findByText('jlesage/firefox-esr:v26.12.2');
  expect(filters.map((filter) => JSON.parse(filter))).toEqual([
    {
      label: [
        'org.label-schema.name=firefox-esr',
        'org.label-schema.vcs-url=https://github.com/jlesage/docker-firefox-esr',
      ],
    },
  ]);
  expect(screen.queryByText(/portainer-agent/)).not.toBeInTheDocument();
  expect(save()).toBeDisabled();
  fireEvent.click(option);
  await waitFor(() => expect(save()).toBeEnabled());
  fireEvent.click(save());

  await waitFor(() =>
    expect(updates).toEqual([
      { RemoteBrowserImage: 'jlesage/firefox-esr:v26.12.2' },
    ])
  );
});

test('a saved legacy image can be cleared but cannot be selected again', async () => {
  const { updates } = setup({ saved: legacy.RepoTags[0], images: [legacy] });
  expect(
    await screen.findByText(/saved image is unavailable or unsupported/)
  ).toBeVisible();
  expect(screen.getByText(legacy.RepoTags[0])).toBeVisible();
  expect(screen.getByText(testedBrowserImage)).toBeVisible();

  await openImages();
  expect(
    screen.getByRole('option', { name: legacy.RepoTags[0] })
  ).toHaveAttribute('aria-disabled', 'true');
  fireEvent.click(await screen.findByText('Not set'));
  fireEvent.click(save());

  await waitFor(() => expect(updates).toEqual([{ RemoteBrowserImage: '' }]));
});

test('says when the image comes from the Server environment', async () => {
  setup({ enabled: true });
  expect(
    await screen.findByText(/using PORTAINER_BROWSER_IMAGE/)
  ).toBeVisible();
});

test('explains when no environment can run a browser', async () => {
  setup({
    environments: [
      createMockEnvironment({
        Id: 2,
        Type: EnvironmentType.Docker,
        URL: 'tcp://host:2375',
      }),
    ],
  });
  expect(
    await screen.findByText(/No environment can run a browser session/)
  ).toBeVisible();
});

test.each([
  ['has a different image', 'remote:1'],
  ['has the same tag', stock.RepoTags[0]],
])('discards the local draft when the new environment %s', async (_, tag) => {
  server.use(
    http.get('/api/endpoints/2/docker/images/json', () =>
      HttpResponse.json([{ ...stock, RepoTags: [tag] }])
    )
  );
  const { updates } = setup({ environments: [remote, local] });
  // The local socket comes first regardless of the order from the API.
  await selectImage(stock.RepoTags[0]);

  await selectRemote();
  await openImages();
  expect(await screen.findByRole('option', { name: tag })).toBeVisible();
  fireEvent.keyDown(screen.getByLabelText('Browser image'), { key: 'Escape' });
  expect(screen.getByText('Not set')).toBeVisible();
  expect(save()).toBeDisabled();
  // Submitting the form directly bypasses the disabled button.
  fireEvent.submit(save().closest('form')!);
  await selectImage(tag);
  expect(updates).toEqual([]);
});

test('blocks a stale draft while the new source loads or fails and still allows clearing', async () => {
  let release: (() => void) | undefined;
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  server.use(
    http.get('/api/endpoints/2/docker/images/json', async () => {
      await pending;
      return HttpResponse.json({ message: 'Agent offline' }, { status: 503 });
    })
  );
  const { updates } = setup({
    saved: legacy.RepoTags[0],
    environments: [local, remote],
  });
  await selectImage(stock.RepoTags[0]);
  await selectRemote();
  const restoreConsole = suppressConsoleLogs();
  try {
    expect(save()).toBeDisabled();
    fireEvent.submit(save().closest('form')!);
    release?.();
    expect(await screen.findByText(/Unable to list the images/)).toBeVisible();
  } finally {
    release?.();
    restoreConsole();
  }
  expect(save()).toBeDisabled();
  fireEvent.submit(save().closest('form')!);
  await openImages();
  fireEvent.click(await screen.findByRole('option', { name: 'Not set' }));
  fireEvent.click(save());
  await waitFor(() => expect(updates).toEqual([{ RemoteBrowserImage: '' }]));
});

test('names images by tag, digest or ID and keeps the saved name', () => {
  const pulledByDigest = {
    ...stock,
    RepoTags: ['<none>:<none>'],
  };
  const unnamed = {
    ...stock,
    Id: 'sha256:unnamed',
    RepoTags: [],
    RepoDigests: null,
  };
  expect(imageReferences([pulledByDigest, unnamed] as never, '')).toStrictEqual(
    ['jlesage/firefox-esr@sha256:aaa', 'sha256:unnamed']
  );
  expect(
    imageReferences([stock] as never, 'jlesage/firefox-esr@sha256:aaa')
  ).toStrictEqual([
    'jlesage/firefox-esr@sha256:aaa',
    'jlesage/firefox-esr:v26.12.2',
  ]);
});

test('checks a saved reference on demand, reports each host separately and links to the right Images page', async () => {
  const hosts = [
    remote,
    { ...remote, Id: 3, Name: 'offline' },
    { ...remote, Id: 4, Name: 'denied' },
    { ...remote, Id: 5, Name: 'custom' },
  ];
  const { updates } = setup({
    saved: stock.RepoTags[0],
    environments: [local, ...hosts],
  });
  const checked: string[] = [];
  server.use(
    http.get(
      /\/api\/endpoints\/\d+\/docker\/images\/.+\/json$/,
      ({ request }) => {
        const path = new URL(request.url).pathname;
        checked.push(path);
        const id = Number(path.split('/')[3]);
        if (id === 2)
          return HttpResponse.json(
            { message: 'No such image' },
            { status: 404 }
          );
        if (id === 3) return new HttpResponse(null, { status: 503 });
        if (id === 4) return new HttpResponse(null, { status: 403 });
        return HttpResponse.json({
          Id: stock.Id,
          Config: {
            Labels: stock.Labels,
            Volumes: id === 5 ? { '/data': {} } : { '/config': {} },
          },
        });
      }
    )
  );
  const check = await screen.findByRole('button', {
    name: 'Check environments',
  });
  await waitFor(() => expect(check).toBeEnabled());
  expect(checked).toEqual([]);
  fireEvent.click(check);
  expect(await screen.findByText('Missing')).toBeVisible();
  expect(await screen.findByText('Available')).toBeVisible();
  expect(screen.getByText('Unable to verify')).toBeVisible();
  expect(screen.getByText('Access denied')).toBeVisible();
  expect(screen.getByText('Unsupported image')).toBeVisible();
  expect(
    screen.getByRole('link', { name: 'Open Images in remote' })
  ).toHaveAttribute('href', expect.stringContaining('/2/docker/images'));
  expect(checked.sort()).toEqual(
    [local, ...hosts].map(
      ({ Id }) => `/api/endpoints/${Id}/docker/images/${stock.RepoTags[0]}/json`
    )
  );
  expect(save()).toBeDisabled();
  expect(updates).toEqual([]);
});

test('a missing image on another host warns without blocking the global setting', async () => {
  const { updates } = setup({ environments: [local, remote] });
  server.use(
    http.get(/\/api\/endpoints\/2\/docker\/images\/.+\/json$/, () =>
      HttpResponse.json({ message: 'No such image' }, { status: 404 })
    )
  );
  await selectImage(stock.RepoTags[0]);
  expect(await screen.findByText('Missing')).toBeVisible();
  fireEvent.click(save());
  await waitFor(() =>
    expect(updates).toEqual([{ RemoteBrowserImage: stock.RepoTags[0] }])
  );
});

test('revalidates the source on submit and blocks a removed image until it is available again', async () => {
  const { updates } = setup();
  await selectImage(stock.RepoTags[0]);
  server.use(
    http.get(
      /\/api\/endpoints\/1\/docker\/images\/.+\/json$/,
      () => HttpResponse.json({ message: 'No such image' }, { status: 404 }),
      { once: true }
    )
  );
  fireEvent.click(save());
  expect(await screen.findByText('Missing')).toBeVisible();
  expect(save()).toBeDisabled();
  fireEvent.submit(save().closest('form')!);
  fireEvent.click(screen.getByRole('button', { name: 'Check environments' }));
  await waitFor(() => expect(save()).toBeEnabled());
  expect(updates).toEqual([]);
});

test('never saves an image with unsupported volumes even if the source lists it', async () => {
  const { updates } = setup();
  server.use(
    http.get(/\/api\/endpoints\/1\/docker\/images\/.+\/json$/, () =>
      HttpResponse.json({
        Id: stock.Id,
        Config: { Labels: stock.Labels, Volumes: { '/data': {} } },
      })
    )
  );
  await openImages();
  fireEvent.click(
    await screen.findByRole('option', { name: stock.RepoTags[0] })
  );
  expect(await screen.findByText('Unsupported image')).toBeVisible();
  expect(save()).toBeDisabled();
  fireEvent.submit(save().closest('form')!);
  expect(updates).toEqual([]);
});

test('does not submit a cancelled source check when leaving Settings', async () => {
  const { updates, unmount } = setup();
  await selectImage(stock.RepoTags[0]);
  let release: (() => void) | undefined;
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  let checking = false;
  server.use(
    http.get(/\/api\/endpoints\/1\/docker\/images\/.+\/json$/, async () => {
      checking = true;
      await pending;
      return HttpResponse.json({
        Id: stock.Id,
        Config: { Labels: stock.Labels },
      });
    })
  );
  fireEvent.click(save());
  await waitFor(() => expect(checking).toBe(true));
  unmount();
  release?.();
  await new Promise((resolve) => setTimeout(resolve, 50));
  expect(updates).toEqual([]);
});

test('limits checks on other hosts and keeps the results visible after saving', async () => {
  const hosts = Array.from({ length: 5 }, (_, n) => ({
    ...remote,
    Id: n + 2,
    Name: `Agent ${n}`,
  }));
  const { updates } = setup({ environments: [local, ...hosts] });
  let release: (() => void) | undefined;
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  let checks = 0;
  server.use(
    http.get(/\/api\/endpoints\/[2-6]\/docker\/images\/.+\/json$/, async () => {
      checks += 1;
      await pending;
      return new HttpResponse(null, { status: 404 });
    })
  );
  try {
    await selectImage(stock.RepoTags[0]);
    await waitFor(() => expect(checks).toBe(2));
    fireEvent.click(save());
    await waitFor(() => expect(updates).toHaveLength(1));
    expect(checks).toBe(2);
  } finally {
    release?.();
  }
  await waitFor(() =>
    expect(screen.getAllByText('Missing')).toHaveLength(hosts.length)
  );
  expect(checks).toBe(hosts.length);
  expect(save()).toBeDisabled();
});
