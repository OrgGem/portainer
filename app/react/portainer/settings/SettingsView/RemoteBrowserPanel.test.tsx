import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { RemoteBrowserPanel, testedBrowserImage } from './RemoteBrowserPanel';

function setup({ image = '', enabled = false } = {}) {
  const updates: unknown[] = [];
  server.use(
    http.get('/api/settings', () =>
      HttpResponse.json(image ? { RemoteBrowserImage: image } : {})
    ),
    http.get('/api/system/status', () =>
      HttpResponse.json(enabled ? { RemoteBrowserEnabled: true } : {})
    ),
    http.put('/api/settings', async ({ request }) => {
      const body = await request.json();
      updates.push(body);
      return HttpResponse.json(body);
    })
  );
  const Panel = withTestQueryProvider(RemoteBrowserPanel);
  render(<Panel />);
  return updates;
}

function field() {
  return screen.findByLabelText('Browser image');
}
function save() {
  return screen.getByRole('button', { name: 'Save remote browser settings' });
}

test('saves the tested image without other settings', async () => {
  const updates = setup();
  expect(await field()).toHaveValue('');
  expect(save()).toBeDisabled();

  fireEvent.click(
    screen.getByRole('button', {
      name: 'Use the tested jlesage/firefox-esr image',
    })
  );
  await waitFor(() => expect(save()).toBeEnabled());
  fireEvent.click(save());

  await waitFor(() =>
    expect(updates).toEqual([{ RemoteBrowserImage: testedBrowserImage }])
  );
});

test('clears a saved image', async () => {
  const updates = setup({ image: 'jlesage/firefox-esr', enabled: true });
  await waitFor(async () =>
    expect(await field()).toHaveValue('jlesage/firefox-esr')
  );

  fireEvent.change(await field(), { target: { value: '' } });
  await waitFor(() => expect(save()).toBeEnabled());
  fireEvent.click(save());

  await waitFor(() => expect(updates).toEqual([{ RemoteBrowserImage: '' }]));
});

test('refuses a name with spaces', async () => {
  setup();
  fireEvent.change(await field(), { target: { value: 'fire fox' } });
  expect(
    await screen.findByText('An image name cannot contain spaces.')
  ).toBeVisible();
  expect(save()).toBeDisabled();
});

test('says when the image comes from the Server environment', async () => {
  setup({ enabled: true });
  expect(
    await screen.findByText(/using PORTAINER_BROWSER_IMAGE/)
  ).toBeVisible();
});
