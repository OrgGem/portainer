import {
  configure,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';
import { vi } from 'vitest';

import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';

import { ActivityLogsView } from '../ActivityLogsView/ActivityLogsView';
import { AuthenticationLogsView } from '../AuthenticationLogsView/AuthenticationLogsView';

import { Settings } from './types';
import { initialFilter, interval, toQuery } from './eventQuery';

vi.mock('../components/DateRangePicker', () => ({
  DateRangePicker: () => null,
}));

const root = '/api/useractivity/audit';
const settings: Settings = {
  version: 9,
  enabled: true,
  categories: ['audit', 'resource'],
  activityDays: 30,
  authenticationDays: 30,
  quotaMiB: 1024,
  minFreeMiB: 1024,
  destinations: [],
};
const status = {
  recording: true,
  count: 11,
  dropped: 0,
  buffered: 1,
  usedBytes: 1024,
  freeBytes: 2048,
};
const event = {
  id: 'a1',
  timestamp: 1700000000,
  actor: { type: 'user', id: 3, name: 'Avery' },
  action: 'resource.update',
  result: 'succeeded',
  category: 'resource',
  correlationId: 'correlation',
  changes: { policy: { before: 'disabled', after: 'observe' } },
};
const page = {
  items: [event],
  snapshot: 'snap',
  sourceStatus: { available: true, partial: false, message: '' },
};

describe('Advanced audit logs', { timeout: 30000 }, () => {
  beforeAll(() => {
    configure({ asyncUtilTimeout: 10000 });
    // jsdom has no native modal support.
    const dialog = HTMLDialogElement.prototype;
    dialog.showModal = function showModal() {
      this.setAttribute('open', '');
    };
    dialog.close = function close() {
      this.removeAttribute('open');
    };
  });

  afterAll(() => {
    configure({ asyncUtilTimeout: 1000 });
    Reflect.deleteProperty(HTMLDialogElement.prototype, 'showModal');
    Reflect.deleteProperty(HTMLDialogElement.prototype, 'close');
  });

  afterEach(() => vi.restoreAllMocks());

  beforeEach(() => {
    server.use(
      http.get(`${root}/settings`, () => HttpResponse.json(settings)),
      http.get(`${root}/status`, () => HttpResponse.json(status)),
      http.get(`${root}/events`, () => HttpResponse.json(page)),
      http.get(`${root}/events/a1`, () => HttpResponse.json(event))
    );
  });

  function setup(auth = false) {
    const Page = withUserProvider(
      withTestQueryProvider(
        withTestRouter(auth ? AuthenticationLogsView : ActivityLogsView)
      )
    );
    render(<Page />);
    return userEvent.setup();
  }

  test('inspects a change on demand and opens related events with the same date range', async () => {
    const requests: URLSearchParams[] = [];
    server.use(
      http.get(`${root}/events`, ({ request }) => {
        requests.push(new URL(request.url).searchParams);
        return HttpResponse.json(page);
      })
    );
    const user = setup();
    await user.click(await screen.findByText('Inspect'));
    await user.click(await screen.findByText('Changes'));
    expect(screen.getByText(/"observe"/)).toBeVisible();
    await user.click(screen.getByRole('button', { name: /Related events/ }));
    await waitFor(() => expect(requests).toHaveLength(2));
    expect(requests[1].get('correlationId')).toBe('correlation');
    expect(requests[1].get('from')).toBe(requests[0].get('from'));
    expect(requests[1].get('to')).toBe(requests[0].get('to'));
  });

  test('keeps the snapshot across pages and resets it only on applying a new query', async () => {
    const requests: URLSearchParams[] = [];
    server.use(
      http.get(`${root}/events`, ({ request }) => {
        requests.push(new URL(request.url).searchParams);
        return HttpResponse.json({ ...page, nextCursor: 'second' });
      })
    );
    const user = setup();
    await user.click(await screen.findByText('Next'));
    await screen.findByText('Page 2');
    expect(requests[1].get('cursor')).toBe('second');
    expect(requests[1].get('snapshot')).toBe('snap');
    fireEvent.change(screen.getByLabelText('Actor'), {
      target: { value: 'Jordan' },
    });
    expect(requests).toHaveLength(2);
    await user.click(screen.getByRole('button', { name: 'Apply filters' }));
    await screen.findByText('Page 1');
    expect(requests[2].has('cursor')).toBe(false);
    expect(requests[2].has('snapshot')).toBe(false);
    expect(requests[2].get('actor')).toBe('Jordan');
  });

  test('blocks export on a partial source and communicates the gap', async () => {
    server.use(
      http.get(`${root}/events`, () =>
        HttpResponse.json({ ...page, partial: true })
      )
    );
    setup();
    await screen.findByText('Avery');
    expect(
      screen.getByRole('button', { name: 'Export as CSV' })
    ).toBeDisabled();
    expect(screen.getByRole('alert')).toHaveTextContent('complete source');
  });

  test('protects cleanup with a preview bound to the settings revision, invalidated after an edit', async () => {
    const bodies: unknown[] = [];
    server.use(
      http.post(`${root}/retention/preview`, () =>
        HttpResponse.json({
          token: 'preview1',
          count: 25,
          files: 1,
          bytes: 100,
          unsent: 9,
        })
      ),
      http.put(`${root}/settings`, async ({ request }) => {
        bodies.push(await request.json());
        return HttpResponse.json({ ...settings, version: 10 });
      })
    );
    const user = setup();
    await user.click(await screen.findByTestId('audit-settings'));
    await user.click(screen.getByRole('button', { name: 'Retention' }));
    await user.click(screen.getByRole('button', { name: '7 days' }));
    await user.click(screen.getByRole('button', { name: 'Preview cleanup' }));
    expect(await screen.findByText(/Unsent to Vector/)).toHaveTextContent('9');
    expect(bodies).toHaveLength(0);
    fireEvent.change(screen.getByLabelText(/Activity storage limit/), {
      target: { value: '512' },
    });
    expect(screen.queryByText(/Unsent to Vector/)).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Preview cleanup' }));
    await user.click(await screen.findByText('Confirm cleanup and save'));
    await screen.findByText('Audit settings saved.');
    expect(bodies).toEqual([
      { ...settings, activityDays: 7, quotaMiB: 512, previewToken: 'preview1' },
    ]);
  });

  test('scopes managed receivers to a single environment with authentication excluded', async () => {
    const sent: unknown[] = [];
    server.use(
      http.post(`${root}/vector/test`, async ({ request }) => {
        sent.push(await request.json());
        return HttpResponse.json({ state: 'Accepted by Vector' });
      })
    );
    const user = setup();
    await user.click(await screen.findByTestId('audit-settings'));
    await user.click(screen.getByRole('button', { name: 'Vector' }));
    await user.click(screen.getByRole('button', { name: 'Add destination' }));
    const dialog = within(screen.getByRole('dialog'));
    for (const [name, value] of [
      ['Destination ID', 'profile-1'],
      ['Display name', 'Local'],
      ['Receiver URL', 'https://vector.internal:8088/audit'],
      ['mTLS profile', 'audit'],
    ]) {
      fireEvent.change(dialog.getByLabelText(name), { target: { value } });
    }
    await user.click(dialog.getByLabelText('Include authentication records'));
    await user.selectOptions(dialog.getByLabelText('Receiver type'), 'managed');
    expect(
      dialog.getByLabelText('Include authentication records')
    ).toBeDisabled();
    expect(
      dialog.getByLabelText('Include authentication records')
    ).not.toBeChecked();
    await user.click(dialog.getByLabelText('Resource protection'));
    expect(
      dialog.getByRole('button', { name: 'Test connection' })
    ).toBeDisabled();
    fireEvent.change(dialog.getByLabelText('Environment ID'), {
      target: { value: '12' },
    });
    await user.click(dialog.getByRole('button', { name: 'Test connection' }));
    await screen.findByText(/Accepted by Vector/);
    expect(sent[0]).toMatchObject({
      authentication: false,
      hideIP: true,
      mode: 'managed',
      environmentId: 12,
      enabled: false,
    });
  });

  test('uses the authentication source and communicates sampling', async () => {
    let source: string | null = null;
    server.use(
      http.get(`${root}/events`, ({ request }) => {
        source = new URL(request.url).searchParams.get('source');
        return HttpResponse.json({
          ...page,
          items: [
            {
              ...event,
              method: 'oauth',
              action: 'login',
              rateLimited: true,
              suppressedRateLimited: 2,
            },
          ],
        });
      })
    );
    setup(true);
    await screen.findByText('Sampled · 2 suppressed');
    expect(source).toBe('authentication');
    expect(screen.getByText('oauth')).toBeVisible();
  });

  test('defaults to the original stack projection when recording is disabled', async () => {
    server.use(
      http.get(`${root}/settings`, () =>
        HttpResponse.json({ ...settings, enabled: false })
      ),
      http.get('/api/useractivity/logs', () =>
        HttpResponse.json({
          logs: [],
          sourceStatus: page.sourceStatus,
          totalCount: 0,
        })
      )
    );
    setup();
    await screen.findByText(/Configuration history contains/);
    await screen.findByText('No activity logs match the selected filters.');
    await screen.findByText(/11 recorded/);
    expect(
      screen.getByRole('button', { name: 'Legacy stack history' })
    ).toHaveAttribute('aria-pressed', 'true');
  });

  test('uses an exclusive end date and omits unset fields from requests', () => {
    const filter = {
      ...initialFilter(),
      from: '2026-08-01',
      to: '2026-08-31',
      actor: '  test  ',
    };
    expect(toQuery(filter)).toEqual({
      from: new Date(2026, 7, 1).getTime() / 1000,
      to: new Date(2026, 8, 1).getTime() / 1000,
      actor: 'test',
    });
    expect(interval({ ...filter, to: '2026-09-01' })).toBeUndefined();
  });

  test('does not reveal legacy data after an audit permission denial', async () => {
    const logged = vi.spyOn(console, 'error').mockImplementation(() => {});
    let reads = 0;
    server.use(
      http.get(`${root}/settings`, () =>
        HttpResponse.json({ message: 'forbidden' }, { status: 403 })
      ),
      http.get('/api/useractivity/logs', () => {
        reads += 1;
        return HttpResponse.json({});
      })
    );
    setup();
    await screen.findByText(/Only Portainer administrators/);
    expect(logged).toHaveBeenCalledWith(
      expect.objectContaining({
        response: expect.objectContaining({ status: 403 }),
      })
    );
    expect(reads).toBe(0);
    expect(screen.queryByRole('button', { name: 'Audit settings' })).toBeNull();
  });

  test('a revision conflict keeps the draft until the admin chooses to reload', async () => {
    const logged = vi.spyOn(console, 'error').mockImplementation(() => {});
    server.use(
      http.put(`${root}/settings`, () =>
        HttpResponse.json({ message: 'conflict' }, { status: 409 })
      )
    );
    const user = setup();
    await user.click(await screen.findByTestId('audit-settings'));
    await user.click(screen.getByLabelText('Record administrative activity'));
    await user.click(screen.getByRole('button', { name: 'Save settings' }));
    await screen.findByText(/preview expired/);
    expect(logged).toHaveBeenCalledWith(
      expect.objectContaining({
        response: expect.objectContaining({ status: 409 }),
      })
    );
    expect(
      screen.getByLabelText('Record administrative activity')
    ).not.toBeChecked();
    await user.click(
      screen.getByRole('button', { name: 'Discard draft and reload' })
    );
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  test('replay only submits the approved range and destination after preview', async () => {
    const requests: unknown[] = [];
    server.use(
      http.get(`${root}/settings`, () =>
        HttpResponse.json({
          ...settings,
          destinations: [
            {
              id: 'primary',
              name: 'Main',
              enabled: true,
              mode: 'dedicated',
              authentication: false,
              environmentId: 0,
              categories: ['audit'],
              hideIP: true,
              url: 'https://receiver/audit',
              profile: 'restricted',
            },
          ],
        })
      ),
      http.post(`${root}/vector/replay/preview`, async ({ request }) => {
        requests.push(await request.json());
        return HttpResponse.json({ token: 'replay1', count: 98, bytes: 512 });
      }),
      http.post(`${root}/vector/replay`, async ({ request }) => {
        requests.push(await request.json());
        return HttpResponse.json({ id: 'job1', state: 'Completed', sent: 98 });
      })
    );
    const user = setup();
    await user.click(await screen.findByTestId('audit-settings'));
    await user.click(screen.getByRole('button', { name: 'Vector' }));
    await user.click(screen.getByText('Replay retained events'));
    const from = '2024-06-01T01:00';
    const to = '2024-06-02T02:00';
    fireEvent.change(screen.getByLabelText('Replay from'), {
      target: { value: from },
    });
    fireEvent.change(screen.getByLabelText('Replay until'), {
      target: { value: to },
    });
    await user.click(screen.getByRole('button', { name: 'Preview replay' }));
    await screen.findByText(/98 events/);
    const scope = {
      id: 'primary',
      from: new Date(from).getTime() / 1000,
      to: new Date(to).getTime() / 1000,
    };
    expect(requests).toEqual([scope]);
    await user.click(screen.getByRole('button', { name: 'Confirm replay' }));
    await screen.findByText(/Completed/);
    expect(requests[1]).toEqual({ ...scope, token: 'replay1' });
  });
});
