import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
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

const stock = {
  Id: 'sha256:stock',
  RepoTags: ['jlesage/firefox-esr:v26.12.2'],
  RepoDigests: ['jlesage/firefox-esr@sha256:aaa'],
};
const agent = {
  Id: 'sha256:agent',
  RepoTags: ['portainer-agent:firefox'],
  RepoDigests: [],
};

function setup({
  saved = '',
  enabled = false,
  images = [stock, agent],
  environments = [local],
} = {}) {
  const updates: unknown[] = [];
  const filters: string[] = [];
  server.use(
    http.get('/api/settings', () =>
      HttpResponse.json(saved ? { RemoteBrowserImage: saved } : {})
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
      // Docker returns each image for the labels it carries.
      const isStock = filter.includes('jlesage');
      return HttpResponse.json(
        images.filter((image) => (image.Id === agent.Id) !== isStock)
      );
    }),
    http.put('/api/settings', async ({ request }) => {
      const body = await request.json();
      updates.push(body);
      return HttpResponse.json(body);
    })
  );
  const Panel = withTestQueryProvider(RemoteBrowserPanel);
  render(<Panel />);
  return { updates, filters };
}

async function openImages() {
  const select = await screen.findByLabelText('Browser image');
  fireEvent.keyDown(select, { key: 'ArrowDown' });
}

function save() {
  return screen.getByRole('button', { name: 'Save remote browser settings' });
}

test('selects one of the browser images of the host', async () => {
  const { updates, filters } = setup();
  await waitFor(() => expect(filters).toHaveLength(2));
  expect(save()).toBeDisabled();

  await openImages();
  expect(await screen.findByText('portainer-agent:firefox')).toBeVisible();
  fireEvent.click(screen.getByText('jlesage/firefox-esr:v26.12.2'));
  fireEvent.click(save());

  await waitFor(() =>
    expect(updates).toEqual([
      { RemoteBrowserImage: 'jlesage/firefox-esr:v26.12.2' },
    ])
  );
  expect(filters.join()).toContain('io.portainer.browser.runtime');
});

test('can unset a saved image that the host does not have', async () => {
  const { updates } = setup({ saved: 'registry/gone:1', images: [] });
  expect(
    await screen.findByText(/saved image is not on this environment/)
  ).toBeVisible();
  expect(screen.getByText('registry/gone:1')).toBeVisible();
  expect(screen.getByText(testedBrowserImage)).toBeVisible();

  await openImages();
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

test('lists the images of the chosen environment, the local socket first', async () => {
  server.use(
    http.get('/api/endpoints/2/docker/images/json', () =>
      HttpResponse.json([{ Id: 'sha256:remote', RepoTags: ['remote:1'] }])
    )
  );
  setup({
    environments: [
      createMockEnvironment({
        Id: 2,
        Name: 'remote',
        Type: EnvironmentType.AgentOnDocker,
      }),
      local,
    ],
  });
  const environment = await screen.findByLabelText('Images from environment');
  await openImages();
  expect(await screen.findByText('jlesage/firefox-esr:v26.12.2')).toBeVisible();

  fireEvent.keyDown(environment, { key: 'ArrowDown' });
  fireEvent.click(await screen.findByText('remote'));
  await openImages();
  expect(await screen.findByText('remote:1')).toBeVisible();
  expect(
    screen.queryByText('jlesage/firefox-esr:v26.12.2')
  ).not.toBeInTheDocument();
});

test('names images by tag, digest or ID and keeps the saved name', () => {
  const pulledByDigest = {
    ...stock,
    RepoTags: ['<none>:<none>'],
  };
  const unnamed = { ...agent, RepoTags: [], RepoDigests: null };
  expect(imageReferences([pulledByDigest, unnamed] as never, '')).toStrictEqual(
    ['jlesage/firefox-esr@sha256:aaa', 'sha256:agent']
  );
  expect(
    imageReferences([stock] as never, 'jlesage/firefox-esr@sha256:aaa')
  ).toStrictEqual([
    'jlesage/firefox-esr@sha256:aaa',
    'jlesage/firefox-esr:v26.12.2',
  ]);
});
