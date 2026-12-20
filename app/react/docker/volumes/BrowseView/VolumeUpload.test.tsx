import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';

import axios from '@/portainer/services/axios/axios';
import { notifySuccess } from '@/portainer/services/notifications';

import { VolumeUpload } from './VolumeUpload';

vi.mock('@/portainer/services/notifications', () => ({
  notifySuccess: vi.fn(),
}));

afterEach(() => {
  vi.restoreAllMocks();
  vi.clearAllMocks();
});

function setup(path = '/') {
  const onComplete = vi.fn();
  const post = vi.spyOn(axios, 'post').mockResolvedValue({ status: 204 });
  function component(relativePath: string) {
    return (
      <VolumeUpload
        endpointId={7}
        volumeId="app-data"
        relativePath={relativePath}
        nodeName="node-a"
        onComplete={onComplete}
      />
    );
  }
  const { rerender, unmount } = render(component(path));
  const input = screen.getByLabelText('Choose files to upload');
  return {
    onComplete,
    post,
    input,
    user: userEvent.setup(),
    moveTo: (next: string) => rerender(component(next)),
    unmount,
  };
}

function file(name: string) {
  return new File(['text'], name);
}

test('allows three concurrent uploads, keeps the original destination, then refreshes once', async () => {
  const { user, input, post, onComplete, moveTo } = setup('/team/docs');
  const files = ['one.txt', 'two.txt', 'three.txt', 'four.txt'].map(file);
  const pending: Array<() => void> = [];
  post.mockImplementation(
    () =>
      new Promise((resolve) => {
        pending.push(() => resolve({ status: 204 }));
      })
  );

  expect(input).toHaveAttribute('multiple');
  await user.upload(input, files);
  expect(post).toHaveBeenCalledTimes(3);
  expect(
    screen.getByRole('button', { name: 'Uploading 0 of 4' })
  ).toBeDisabled();
  moveTo('/other');
  pending[1]();
  await screen.findByText('Uploading 1 of 4');
  expect(post).toHaveBeenCalledTimes(4);
  expect(onComplete).not.toHaveBeenCalled();
  pending[0]();
  pending[2]();
  pending[3]();
  await waitFor(() => expect(onComplete).toHaveBeenCalledOnce());
  post.mock.calls.forEach(([url, body, config], index) => {
    expect(url).toBe('/endpoints/7/docker/v2/browse/put');
    expect((body as FormData).get('Path')).toBe('/team/docs');
    expect((body as FormData).get('file')).toBe(files[index]);
    expect(config).toMatchObject({
      params: { volumeID: 'app-data' },
      headers: { 'X-PortainerAgent-Target': 'node-a' },
    });
  });
  expect(notifySuccess).toHaveBeenCalledOnce();
  expect(screen.getByRole('button', { name: 'Upload files' })).toBeEnabled();
});

test('reports individual failures, refreshes successful uploads and accepts the same file again', async () => {
  const { user, input, post, onComplete } = setup();
  post.mockRejectedValueOnce({
    isAxiosError: true,
    response: { status: 403, data: { message: 'Permission denied' } },
  });
  const retry = file('failed.txt');
  await user.upload(input, [retry, file('ok.txt')]);
  const report = await screen.findByRole('alert');
  expect(report).toHaveTextContent('failed.txt');
  expect(report).toHaveTextContent('Permission denied');
  expect(report).not.toHaveTextContent('ok.txt');
  expect(screen.getByRole('dialog')).toHaveTextContent('Uploaded 1 of 2');
  expect((post.mock.calls[0][1] as FormData).get('Path')).toBe('/');
  expect(onComplete).toHaveBeenCalledOnce();
  expect(notifySuccess).not.toHaveBeenCalled();

  await user.click(screen.getByTestId('volume-upload-close'));
  await user.upload(input, retry);
  await waitFor(() => expect(onComplete).toHaveBeenCalledTimes(2));
  expect(notifySuccess).toHaveBeenCalledOnce();
});

test('skips duplicate and invalid names without sending a request', async () => {
  const { user, input, post, onComplete } = setup();
  await user.upload(
    input,
    ['same.txt', 'same.txt', 'a/b', '..', 'a\\b'].map(file)
  );
  const report = await screen.findByRole('alert');
  expect(report).toHaveTextContent('Duplicate file name');
  expect(report).toHaveTextContent('path separators');
  expect(screen.getByRole('dialog')).toHaveTextContent('Uploaded 0 of 5');
  expect(post).not.toHaveBeenCalled();
  expect(onComplete).not.toHaveBeenCalled();
});

test('leaving the volume cancels active requests and drops the rest of the queue', async () => {
  const { user, input, post, unmount, onComplete } = setup();
  post.mockImplementation(
    (_url, _body, config) =>
      new Promise((_resolve, reject) => {
        config?.signal?.addEventListener?.('abort', () =>
          reject(new Error('Stopped'))
        );
      })
  );
  await user.upload(input, ['a', 'b', 'c', 'd'].map(file));
  unmount();
  await waitFor(() => {
    expect(post).toHaveBeenCalledTimes(3);
    post.mock.calls.forEach(([, , config]) =>
      expect(config?.signal?.aborted).toBe(true)
    );
  });
  expect(onComplete).not.toHaveBeenCalled();
  expect(notifySuccess).not.toHaveBeenCalled();
});

test('never offers host uploads when no volume is selected', () => {
  render(
    <VolumeUpload
      endpointId={7}
      volumeId=""
      relativePath="/"
      onComplete={vi.fn()}
    />
  );
  expect(
    screen.queryByLabelText('Choose files to upload')
  ).not.toBeInTheDocument();
});
