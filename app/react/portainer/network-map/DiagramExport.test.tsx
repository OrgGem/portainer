import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';

import { DiagramExport } from './DiagramExport';

const saveAs = vi.hoisted(() => vi.fn());
vi.mock('file-saver', () => ({ saveAs }));

beforeAll(() => {
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
    },
  });
});

afterAll(() => {
  Reflect.deleteProperty(HTMLDialogElement.prototype, 'showModal');
  Reflect.deleteProperty(HTMLDialogElement.prototype, 'close');
});

it('requires explicit download, saves the exact preview and resets naming opt-in on reopen', async () => {
  const user = userEvent.setup();
  render(
    <DiagramExport
      graph={{
        nodes: [{ key: 'private', kind: 'network', name: 'Internal' }],
        edges: [],
      }}
    />
  );
  const open = screen.getByRole('button', { name: 'Export' });
  await user.click(open);
  expect(
    screen.getByRole('img', { name: 'Diagram preview' }).getAttribute('src')
  ).not.toMatch(/Internal|private/);
  expect(
    screen.queryByRole('option', { name: 'JSON infrastructure' })
  ).not.toBeInTheDocument();
  await user.selectOptions(screen.getByRole('combobox'), 'csv');
  const preview = screen.getByLabelText('File preview');
  expect(preview).toHaveTextContent('Network 1');
  await user.click(screen.getByRole('checkbox'));
  expect(preview).toHaveTextContent('Internal');
  expect(saveAs).not.toHaveBeenCalled();
  await user.click(screen.getByRole('button', { name: 'Download CSV' }));
  expect(saveAs).toHaveBeenCalledWith(expect.any(Blob), 'network-map.csv');
  const file = saveAs.mock.calls[0][0];
  const text = await new Promise((resolve) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result);
    reader.readAsText(file);
  });
  expect(text).toEqual(preview.textContent);
  await user.click(screen.getByRole('button', { name: 'Close export' }));
  await user.click(open);
  expect(screen.getByRole('checkbox')).not.toBeChecked();
});
