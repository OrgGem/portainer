import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';

import { ArchivePage, ArchiveResults } from './ArchiveResults';

const saveAs = vi.hoisted(() => vi.fn());
vi.mock('file-saver', () => ({ saveAs }));

const entry = {
  Timestamp: '2026-03-14T08:42:36.127Z',
  ContainerID: 'aca61617c4d2'.padEnd(64, '1'),
  ContainerName: 'worker-2',
  Stream: 'stderr',
  Line: '<script>alert("oops")</script> [ERROR] [error] retry',
};

const page: ArchivePage = {
  Entries: [
    entry,
    {
      ...entry,
      Timestamp: '2026-03-14T08:05:00Z',
      Stream: 'stdout',
      Line: 'started',
    },
  ],
  Scanned: 14,
  Matched: 2,
  Skipped: 0,
  Partial: false,
  Truncated: false,
  Files: 1,
  Fields: { Time: true, ContainerID: true, ContainerName: true, Stream: true },
};

function region() {
  return screen.getByRole('region', { name: 'Archived log lines' });
}

test('renders raw log lines safely, highlights literal matches and toggles wrapping and timestamps', async () => {
  const user = userEvent.setup();
  render(<ArchiveResults page={page} search="[error]" />);
  expect(screen.getByRole('status')).toHaveTextContent(
    '2 shown2 matched14 scanned1 file'
  );
  expect(screen.queryByLabelText('Raw lines')).toBeNull();
  const panel = region();
  expect(panel.querySelector('script')).toBeNull();
  expect(panel).toHaveTextContent(entry.Line);
  expect(
    Array.from(panel.querySelectorAll('mark'), (m) => m.textContent)
  ).toEqual(['[ERROR]', '[error]']);
  expect(within(panel).getAllByText('worker-2')).toHaveLength(2);
  expect(within(panel).getByText('stderr')).toBeVisible();
  expect(within(panel).getByText('stdout')).toBeVisible();
  expect(panel.querySelector('time')).toHaveAttribute(
    'datetime',
    entry.Timestamp
  );
  expect(panel).toHaveAttribute('data-wrap', 'true');
  await user.click(screen.getByLabelText('Wrap lines'));
  await user.click(screen.getByLabelText('Timestamps'));
  expect(panel).toHaveAttribute('data-wrap', 'false');
  expect(panel.querySelector('time')).toBeNull();
});

test('shows matching messages by default, preserving raw-only matches and missing messages', async () => {
  const user = userEvent.setup();
  const message = {
    ...entry,
    Line: '{"msg":"GET /path","code":200}',
    Message: 'GET /path',
  };
  const rawMatch = { ...entry, Line: 'get;OK', Message: 'OK' };
  const fallback = { ...entry, Line: 'GET /other' };
  render(
    <ArchiveResults
      page={{ ...page, Entries: [message, rawMatch, fallback] }}
      search="get"
    />
  );
  const toggle = screen.getByLabelText('Raw lines');
  expect(toggle).not.toBeChecked();
  expect(region()).toHaveTextContent('GET /path');
  expect(region()).not.toHaveTextContent('"code"');
  expect(region()).toHaveTextContent(rawMatch.Line);
  expect(region()).toHaveTextContent(fallback.Line);
  expect(region().querySelectorAll('mark')).toHaveLength(3);
  await user.click(toggle);
  expect(region()).toHaveTextContent(message.Line);
  expect(region()).toHaveTextContent(rawMatch.Line);
});

test('copies decoded messages or full archived lines according to the selected view', async () => {
  const user = userEvent.setup();
  vi.stubGlobal('isSecureContext', true);
  try {
    const row = { ...entry, Line: 'worker-2;"hello"', Message: 'hello' };
    render(<ArchiveResults page={{ ...page, Entries: [row] }} search="" />);
    const copy = screen.getByRole('button', { name: 'Copy' });
    await user.click(copy);
    expect(await navigator.clipboard.readText()).toBe('hello');
    await user.click(screen.getByLabelText('Raw lines'));
    await user.click(copy);
    expect(await navigator.clipboard.readText()).toBe(row.Line);
  } finally {
    vi.unstubAllGlobals();
  }
});

test('keeps long lines intact and bounds the highlight count', () => {
  const line = 'Z'.repeat(16000);
  render(
    <ArchiveResults
      page={{ ...page, Entries: [{ ...entry, Line: line }] }}
      search="z"
    />
  );
  expect(region().querySelectorAll('mark')).toHaveLength(8);
  expect(region()).toHaveTextContent(line);
});

test('hourly archives show a range and fall back to short ID for missing names', () => {
  render(
    <ArchiveResults
      page={{
        ...page,
        Fields: { ...page.Fields, Time: false },
        Entries: [
          { ...entry, Timestamp: '2026-03-14T08:00:00Z', ContainerName: '' },
        ],
      }}
      search=""
    />
  );
  expect(screen.getByLabelText('Hour ranges')).toBeChecked();
  expect(region().querySelector('time')).toHaveTextContent(
    /\d\d:\d\d–\d\d:\d\d/
  );
  expect(screen.getByText(entry.ContainerID.slice(0, 12))).toHaveAttribute(
    'title',
    entry.ContainerID
  );
});

test('distinguishes absent archives, unmatched records and partial scans with no results', () => {
  const empty = { ...page, Entries: [], Matched: 0 };
  const { rerender } = render(
    <ArchiveResults page={{ ...empty, Files: 0, Scanned: 0 }} search="" />
  );
  expect(screen.getByText(/No archive files/)).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Download' })).toBeNull();
  rerender(<ArchiveResults page={{ ...empty, Skipped: 14 }} search="" />);
  expect(screen.getByText(/No readable entries/)).toBeVisible();
  rerender(<ArchiveResults page={empty} search="missing" />);
  expect(screen.getByText(/No entries match these filters/)).toBeVisible();
  rerender(
    <ArchiveResults
      page={{ ...empty, Partial: true, Truncated: true, Skipped: 2 }}
      search="missing"
    />
  );
  expect(screen.getByRole('alert')).toHaveTextContent('Partial scan');
  expect(screen.getByRole('alert')).toHaveTextContent('Results truncated');
  expect(screen.getByRole('alert')).toHaveTextContent('Skipped 2');
  expect(
    screen.getByText(/No entries matched in the scanned portion/)
  ).toBeVisible();
});

test('copies and downloads only the displayed records in the chosen order', async () => {
  const user = userEvent.setup();
  vi.stubGlobal('isSecureContext', true);
  try {
    render(<ArchiveResults page={page} search="[error]" />);
    await user.selectOptions(screen.getByLabelText('Log order'), 'oldest');
    expect(region().querySelector('time')).toHaveAttribute(
      'datetime',
      page.Entries[1].Timestamp
    );
    await user.click(screen.getByRole('button', { name: 'Copy' }));
    expect(await navigator.clipboard.readText()).toBe('started\n' + entry.Line);
    expect(saveAs).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Download' }));
    expect(saveAs).toHaveBeenCalledWith(expect.any(Blob), 'archived-logs.log');
    const text = await new Promise((resolve) => {
      const reader = new FileReader();
      reader.onload = () => resolve(reader.result);
      reader.readAsText(saveAs.mock.calls[0][0]);
    });
    expect(text).toBe('started\n' + entry.Line + '\n');
    expect(page.Entries[0]).toBe(entry);
  } finally {
    vi.unstubAllGlobals();
  }
});
