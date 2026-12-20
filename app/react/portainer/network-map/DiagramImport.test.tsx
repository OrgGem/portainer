import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';

import { DiagramImport } from './DiagramImport';

const draft = {
  version: 1,
  name: 'Quiet lab',
  devices: [
    {
      id: 'router',
      name: '<img src="https://example.invalid">',
      kind: 'router',
      parentId: '',
      note: '',
      ports: [],
    },
  ],
  links: [],
  positions: {},
};

beforeAll(() => {
  // jsdom does not implement modal dialogs.
  const dialog = HTMLDialogElement.prototype;
  dialog.showModal = function showModal() {
    this.setAttribute('open', '');
  };
  dialog.close = function close() {
    this.removeAttribute('open');
  };
});

afterAll(() => {
  Reflect.deleteProperty(HTMLDialogElement.prototype, 'showModal');
  Reflect.deleteProperty(HTMLDialogElement.prototype, 'close');
});

test('previews a local file as text, clears invalid selections, and opens only after confirmation', async () => {
  const onImport = vi.fn();
  const user = userEvent.setup();
  render(<DiagramImport environmentIds={[3]} onImport={onImport} />);
  await user.click(screen.getByRole('button', { name: 'Import' }));
  const input = screen.getByLabelText('Diagram JSON file');
  const confirm = screen.getByRole('button', { name: 'Open private draft' });
  const file = new File([JSON.stringify(draft)], 'lab.json', {
    type: 'application/json',
  });
  expect(confirm).toBeDisabled();
  await user.upload(input, file);
  expect(await screen.findByText('Quiet lab')).toBeVisible();
  expect(screen.getByText(/<img src/)).toBeVisible();
  expect(screen.queryByRole('img')).toBeNull();
  expect(onImport).not.toHaveBeenCalled();

  await user.upload(
    input,
    new File(['{}'], 'bad.json', { type: 'application/json' })
  );
  expect(await screen.findByRole('alert')).toHaveTextContent(/version 1/);
  expect(confirm).toBeDisabled();
  expect(screen.queryByText('Quiet lab')).toBeNull();

  await user.upload(input, file);
  await screen.findByText('Quiet lab');
  await user.click(confirm);
  expect(onImport).toHaveBeenCalledWith({ ...draft, environmentIds: [3] });
  expect(screen.queryByRole('dialog')).toBeNull();
});

test('rejects oversize and malformed UTF-8 inputs before preview', async () => {
  const user = userEvent.setup();
  render(<DiagramImport environmentIds={[1]} onImport={vi.fn()} />);
  await user.click(screen.getByRole('button', { name: 'Import' }));
  const input = screen.getByLabelText('Diagram JSON file');
  const options = { type: 'application/json' };
  await user.upload(
    input,
    new File([new Uint8Array(524289)], 'huge.json', options)
  );
  expect(screen.getByRole('alert')).toHaveTextContent(/512 KiB/);
  await user.upload(
    input,
    new File([new Uint8Array([0xff])], 'bad.json', options)
  );
  expect(await screen.findByRole('alert')).toHaveTextContent(/UTF-8/);
  await user.click(screen.getByRole('button', { name: 'Cancel' }));
  expect(screen.queryByRole('dialog')).toBeNull();
});
