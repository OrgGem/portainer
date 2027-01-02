import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { Role } from '@/portainer/users/types';
import {
  createMockEnvironment,
  createMockUser,
} from '@/react-tools/test-mocks';
import { EnvironmentType } from '@/react/portainer/environments/types';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import { server } from '@/setup-tests/server';

import { BrowserView } from './BrowserView';
import { browserSocketUrl, supportsBrowser, validPath } from './target';

vi.mock('@uirouter/react', async (original) => ({
  ...(await original<object>()),
  useCurrentStateAndParams: () => ({ params: { endpointId: '1', id: 'web' } }),
}));

const fullId = 'b'.repeat(64);
const socketClose = vi.fn();
const clientDisconnect = vi.fn();
const clientFocus = vi.fn();
const clientPaste = vi.fn();
const clientKey = vi.fn();
const screens: EventTarget[] = [];
const sockets: FakeSocket[] = [];

class FakeSocket extends EventTarget {
  constructor(readonly url: string) {
    super();
    sockets.push(this);
  }

  close = socketClose;
}

vi.mock('@novnc/novnc', () => ({
  default: class extends EventTarget {
    constructor() {
      super();
      screens.push(this);
    }

    disconnect = clientDisconnect;

    focus = clientFocus;

    clipboardPasteFrom = clientPaste;

    sendKey = clientKey;
  },
}));

beforeEach(() => {
  sockets.length = 0;
  screens.length = 0;
  vi.clearAllMocks();
  vi.stubGlobal('WebSocket', FakeSocket);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

function setup({ role = Role.Admin, enabled = true, running = true } = {}) {
  server.use(
    http.get('/api/system/status', () =>
      HttpResponse.json(enabled ? { RemoteBrowserEnabled: true } : {})
    ),
    http.get('/api/endpoints/1', () =>
      HttpResponse.json(
        createMockEnvironment({ Id: 1, Type: EnvironmentType.AgentOnDocker })
      )
    ),
    http.get('/api/endpoints/1/docker/containers/web/json', () =>
      HttpResponse.json({
        Id: fullId,
        Name: '/web',
        State: { Running: running },
        HostConfig: { NetworkMode: 'bridge' },
        Config: { ExposedPorts: { '8080/tcp': {}, '53/udp': {} } },
        NetworkSettings: {
          Ports: {
            '8080/tcp': [{ HostPort: '4000' }],
            '3000/tcp': null,
          },
        },
      })
    )
  );
  const Page = withTestQueryProvider(
    withTestRouter(
      withUserProvider(BrowserView, createMockUser({ Role: role }))
    )
  );
  return { ...render(<Page />), user: userEvent.setup() };
}

async function start() {
  const { user, unmount } = setup();
  await user.click(
    await screen.findByRole('button', { name: 'Start browser session' })
  );
  await waitFor(() => expect(sockets).toHaveLength(1));
  return { user, unmount };
}

it('requires a Portainer administrator even on the direct route', async () => {
  setup({ role: Role.Standard });
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Only Portainer administrators'
  );
  expect(sockets).toHaveLength(0);
});

it('does not offer sessions on an unconfigured server or older version', async () => {
  setup({ enabled: false });
  expect(await screen.findByText(/Remote browser is disabled/)).toBeVisible();
  expect(screen.getByText('jlesage/firefox-esr')).toBeVisible();
  expect(sockets).toHaveLength(0);
});

it('rejects stopped containers', async () => {
  setup({ running: false });
  expect(await screen.findByText(/Select a running application/)).toBeVisible();
  expect(sockets).toHaveLength(0);
});

it('suggests internal TCP ports, supports manual ports and uses a same-origin cookie-authenticated socket on explicit start', async () => {
  const { user } = setup();
  const port = await screen.findByLabelText('Container port');
  expect(port).toHaveValue('3000');
  expect(screen.getByText('Browser Worker')).toBeVisible();
  const list = document.querySelectorAll<HTMLDataElement>(
    '#browser-ports option'
  );
  expect(Array.from(list, (option) => option.value)).toEqual(['3000', '8080']);
  expect(screen.getByLabelText('Host')).toHaveAttribute('readonly');
  const button = screen.getByRole('button', { name: 'Start browser session' });
  fireEvent.change(port, { target: { value: '65536' } });
  expect(button).toBeDisabled();
  fireEvent.change(port, { target: { value: '8443' } });
  await user.selectOptions(screen.getByLabelText('Protocol'), 'https');
  const path = screen.getByLabelText('Start path');
  fireEvent.change(path, { target: { value: '//other-host' } });
  expect(button).toBeDisabled();
  fireEvent.change(path, { target: { value: '/admin' } });
  expect(sockets).toHaveLength(0);
  await user.click(button);
  await waitFor(() => expect(sockets).toHaveLength(1));
  const url = new URL(sockets[0].url);
  expect(url.host).toBe(window.location.host);
  expect(url.pathname).toBe('/api/websocket/browser');
  expect(Object.fromEntries(url.searchParams)).toEqual({
    endpointId: '1',
    id: fullId,
    protocol: 'https',
    port: '8443',
    path: '/admin',
  });
  act(() => {
    screens[0].dispatchEvent(new Event('connect'));
  });
  expect(screen.getByText('Connected')).toBeVisible();
  expect(clientFocus).toHaveBeenCalledOnce();
  await user.click(screen.getByRole('button', { name: 'Disconnect' }));
  expect(clientDisconnect).toHaveBeenCalledOnce();
  expect(socketClose).toHaveBeenCalledOnce();
  expect(await screen.findByLabelText('Container port')).toHaveValue('8443');
});

it('expands and restores the same remote display without reconnecting', async () => {
  const { user } = await start();
  const viewport = screen.getByTestId('browser-viewport');
  const toggle = screen.getByRole('button', { name: 'Expand' });
  expect(toggle).toBeDisabled();
  act(() => {
    screens[0].dispatchEvent(new Event('connect'));
  });

  await user.click(toggle);
  expect(
    screen.getByRole('button', { name: 'Restore', expanded: true })
  ).toBeEnabled();
  expect(screen.getByTestId('browser-viewport')).toBe(viewport);

  await user.click(toggle);
  expect(
    screen.getByRole('button', { name: 'Expand', expanded: false })
  ).toBeEnabled();
  expect(screen.getByTestId('browser-viewport')).toBe(viewport);
  expect(sockets).toHaveLength(1);
  expect(screens).toHaveLength(1);
  expect(socketClose).not.toHaveBeenCalled();
  expect(clientDisconnect).not.toHaveBeenCalled();
});

it('pastes text into the remote browser and returns focus to it', async () => {
  const { user } = await start();
  const toggle = screen.getByRole('button', { name: 'Paste text' });
  expect(toggle).toBeDisabled();
  act(() => {
    screens[0].dispatchEvent(new Event('connect'));
  });
  clientFocus.mockClear();

  await user.click(toggle);
  const send = screen.getByRole('button', { name: 'Paste into browser' });
  expect(send).toBeDisabled();
  const field = screen.getByLabelText(/Click the field in the remote browser/);
  expect(field).toHaveFocus();
  await user.type(field, 'mật khẩu');
  await user.click(send);

  expect(clientPaste).toHaveBeenCalledExactlyOnceWith('mật khẩu');
  expect(clientKey.mock.calls).toEqual([
    [0xffe3, 'ControlLeft', true],
    [0x0076, 'KeyV'],
    [0xffe3, 'ControlLeft', false],
  ]);
  expect(clientPaste.mock.invocationCallOrder[0]).toBeLessThan(
    clientKey.mock.invocationCallOrder[0]
  );
  expect(clientFocus).toHaveBeenCalledOnce();
  expect(field).not.toBeInTheDocument();

  // The text is not kept for the next time the form opens.
  await user.click(toggle);
  expect(
    screen.getByLabelText(/Click the field in the remote browser/)
  ).toHaveValue('');
  await user.click(screen.getByRole('button', { name: 'Cancel' }));
  expect(clientPaste).toHaveBeenCalledOnce();
});

it('closes the stream when leaving during startup', async () => {
  const { unmount } = await start();
  unmount();
  expect(clientDisconnect).toHaveBeenCalledOnce();
  expect(socketClose).toHaveBeenCalledOnce();
});

it('closes an active session when the page is hidden for navigation', async () => {
  await start();
  act(() => {
    screens[0].dispatchEvent(new Event('connect'));
    window.dispatchEvent(new Event('pagehide'));
  });
  expect(clientDisconnect).toHaveBeenCalledOnce();
  expect(socketClose).toHaveBeenCalledOnce();
  expect(
    await screen.findByRole('button', { name: 'Start browser session' })
  ).toBeEnabled();
});

it('displays server refusal and requires another explicit start', async () => {
  await start();
  act(() => {
    sockets[0].dispatchEvent(
      new CloseEvent('close', { reason: 'Host is busy.' })
    );
    screens[0].dispatchEvent(new Event('disconnect'));
  });
  expect(await screen.findByRole('alert')).toHaveTextContent('Host is busy.');
  expect(
    screen.getByRole('button', { name: 'Start browser session' })
  ).toBeEnabled();
  expect(sockets).toHaveLength(1);
});

it('keeps Portainer base path prefixes on the socket', () => {
  const base = document.createElement('base');
  base.id = 'base';
  base.href = '/portainer/';
  document.head.appendChild(base);
  try {
    const url = new URL(browserSocketUrl(1, fullId, 'http', '8080', '/'));
    expect(url.pathname).toBe('/portainer/api/websocket/browser');
    expect(url.protocol).toBe(
      window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    );
  } finally {
    base.remove();
  }
});

it.each([
  '',
  'relative',
  '//user@host',
  '/?token=1',
  '/#fragment',
  '/%21',
  '/with space',
  '/a\\b',
  '/x\n',
  '/'.padEnd(513, 'x'),
])('rejects invalid path %j', (path) => {
  expect(validPath(path)).toBe(false);
});

it('only supports local Docker sockets and standard Agents with eligible networking', () => {
  const local = createMockEnvironment({ URL: 'unix:///var/run/docker.sock' });
  const app = { Id: fullId, State: { Running: true } };
  expect(supportsBrowser(local, app)).toBe(true);
  expect(supportsBrowser(local, { ...app, Platform: 'windows' })).toBe(false);
  expect(
    supportsBrowser(local, {
      ...app,
      Mounts: [{ Source: '/var/run/docker.sock' }],
    })
  ).toBe(false);
  for (const label of [
    'io.portainer.agent',
    'io.portainer.browser.session',
    'io.portainer.browser.runtime',
  ]) {
    expect(
      supportsBrowser(local, {
        ...app,
        Config: { Labels: { [label]: 'true' } },
      })
    ).toBe(false);
  }
  expect(
    supportsBrowser({ ...local, Type: EnvironmentType.EdgeAgentOnDocker }, app)
  ).toBe(false);
  expect(supportsBrowser({ ...local, URL: 'tcp://docker:2376' }, app)).toBe(
    false
  );
  expect(
    supportsBrowser(local, { ...app, HostConfig: { NetworkMode: 'host' } })
  ).toBe(false);
});
