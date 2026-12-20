import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';

import { CreateDirectory } from './CreateDirectory';

vi.mock('@/portainer/services/notifications', () => ({
  notifySuccess: vi.fn(),
}));

const route = '/api/endpoints/1/docker/v2/browse/mkdir';

async function openDialog(parent: string, nodeName?: string) {
  const onComplete = vi.fn();
  const user = userEvent.setup();
  render(
    <CreateDirectory
      endpointId={1}
      volumeId="app-data"
      nodeName={nodeName}
      relativePath={parent}
      onComplete={onComplete}
    />
  );
  await user.click(screen.getByRole('button', { name: 'Create directory' }));
  return {
    user,
    onComplete,
    input: screen.getByLabelText('Directory path'),
    submit: screen.getByRole('button', { name: 'Create' }),
  };
}

test.each([
  {
    parent: '/',
    path: 'test_sub1/test_sub_sub1/final_sub_directory',
    node: undefined,
  },
  { parent: '/team docs/2026', path: 'báo cáo/A&B + C', node: 'worker-1' },
])(
  'creates a nested directory under $parent and refreshes once',
  async ({ parent, path, node }) => {
    const requests: Request[] = [];
    server.use(
      http.post(route, ({ request }) => {
        requests.push(request);
        return new HttpResponse(null, { status: 204 });
      })
    );

    const { user, onComplete, input, submit } = await openDialog(parent, node);
    await user.type(input, path);
    await user.click(submit);
    await waitFor(() => expect(onComplete).toHaveBeenCalledOnce());
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(requests).toHaveLength(1);
    expect(Object.fromEntries(new URL(requests[0].url).searchParams)).toEqual({
      volumeID: 'app-data',
      parent,
      path,
    });
    expect(requests[0].headers.get('X-PortainerAgent-Target')).toBe(
      node ?? null
    );
  }
);

test('rejects invalid paths and counts the current directory towards the depth limit', async () => {
  const { input, submit, onComplete } = await openDialog('/team/docs');
  expect(submit).toBeDisabled();
  for (const path of [
    '/absolute',
    'one/../two',
    'one/./two',
    'one//two',
    'one/',
    'one\\two',
    'D:/data',
    ' one/two',
    'ế'.repeat(86),
    Array(63).fill('sub').join('/'),
  ]) {
    fireEvent.change(input, { target: { value: path } });
    expect(submit).toBeDisabled();
  }
  fireEvent.change(input, {
    target: { value: Array(62).fill('sub').join('/') },
  });
  expect(submit).toBeEnabled();
  expect(onComplete).not.toHaveBeenCalled();
});

test('keeps the path and reports denied writes without refreshing', async () => {
  server.use(
    http.post(route, () =>
      HttpResponse.json({ message: 'Permission denied' }, { status: 403 })
    )
  );
  const { user, onComplete, input, submit } = await openDialog('/team');
  await user.type(input, 'reports/today');
  await user.click(submit);
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Permission denied'
  );
  expect(input).toHaveValue('reports/today');
  expect(submit).toBeEnabled();
  expect(onComplete).not.toHaveBeenCalled();
});
