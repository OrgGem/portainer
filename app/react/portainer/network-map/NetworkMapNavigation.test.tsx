import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, vi } from 'vitest';

import axios from '@/portainer/services/axios/axios';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import {
  createMockEnvironment,
  createMockUser,
} from '@/react-tools/test-mocks';

import { NetworkMapLink } from './NetworkMapLink';
import { NetworkMapView } from './NetworkMapView';

vi.mock('@uirouter/react', async (importOriginal: () => Promise<object>) => ({
  ...(await importOriginal()),
  useCurrentStateAndParams: () => ({
    params: { endpointId: '7', environmentId: '7', focus: 'project/store' },
  }),
}));

vi.mock('@@/PageHeader', () => ({ PageHeader: () => null }));

vi.mock('./MapPanel', () => ({
  MapPanel: ({ initialFocus }: { initialFocus?: string }) => (
    <div>Selected {initialFocus || 'none'}</div>
  ),
}));

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

function mountLink(role = 1, type = 2, swarm = false) {
  const get = vi.spyOn(axios, 'get').mockImplementation(
    async (url) =>
      ({
        data: url.endsWith('/info')
          ? { Swarm: { NodeID: swarm ? 'manager' : '' } }
          : createMockEnvironment({ Id: 7, Type: type }),
      }) as Awaited<ReturnType<typeof axios.get>>
  );
  const Link = withUserProvider(
    withTestQueryProvider(
      withTestRouter(NetworkMapLink, {
        stateConfig: [
          { name: 'portainer', url: '/' },
          {
            name: 'portainer.networkMap',
            url: 'network-map?environmentId&focus',
          },
        ],
        route: 'portainer',
      })
    ),
    createMockUser({ Role: role })
  );
  render(<Link kind="project" id="store-1" />);
  return get;
}

test.each([1, 2])(
  'links to the full project within supported Docker environment type %i',
  async (type) => {
    mountLink(1, type);
    const link = await screen.findByRole('link', { name: 'View on map' });
    expect(decodeURIComponent(link.getAttribute('href') || '')).toContain(
      'network-map?environmentId=7&focus=project/store-1'
    );
  }
);

test('regular users never load the map link prerequisites', () => {
  expect(mountLink(2)).not.toHaveBeenCalled();
  expect(screen.queryByText('View on map')).toBeNull();
});

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

test.each([
  [2, true],
  [4, false],
] as const)(
  'skips Swarm and unsupported environment links (type %i)',
  async (type, swarm) => {
    vi.useFakeTimers();
    const get = mountLink(1, type, swarm);
    await advance(100);
    expect(get).toHaveBeenCalledTimes(swarm ? 2 : 1);
    expect(screen.queryByText('View on map')).toBeNull();
  }
);

async function renderMap() {
  vi.useFakeTimers();
  const get = vi.spyOn(axios, 'get').mockImplementation(async (url) => {
    if (url.endsWith('/endpoints') || url === 'endpoints') {
      return {
        data: [
          { Id: 1, Name: 'Local', Type: 1 },
          { Id: 7, Name: 'Remote', Type: 2 },
        ],
      } as Awaited<ReturnType<typeof axios.get>>;
    }
    await new Promise<void>((resolve) => {
      setTimeout(resolve, 5000);
    });
    return { data: [] } as Awaited<ReturnType<typeof axios.get>>;
  });
  const View = withUserProvider(
    withTestQueryProvider(withTestRouter(NetworkMapView))
  );
  render(<View />);
  await advance(100);
  return get;
}

test('polling is opt-in, waits after completion and pauses in a hidden tab', async () => {
  const visibility = vi
    .spyOn(document, 'visibilityState', 'get')
    .mockReturnValue('visible');
  const get = await renderMap();
  await advance(70000);
  expect(get).toHaveBeenCalledTimes(3);
  expect(screen.getByText('Selected project/store')).toBeInTheDocument();
  fireEvent.change(screen.getByLabelText('Auto-refresh'), {
    target: { value: '30000' },
  });
  await advance(30010);
  expect(get).toHaveBeenCalledTimes(5);
  await advance(34980);
  expect(get).toHaveBeenCalledTimes(5);
  await advance(20);
  expect(get).toHaveBeenCalledTimes(7);
  visibility.mockReturnValue('hidden');
  await advance(70000);
  expect(get).toHaveBeenCalledTimes(7);
  visibility.mockReturnValue('visible');
  await advance(30000);
  expect(get).toHaveBeenCalledTimes(9);
});

test('applies a new environment without displaying data from the previous selection', async () => {
  const get = await renderMap();
  await advance(5100);
  expect(screen.getByText('Selected project/store')).toBeInTheDocument();
  fireEvent.click(screen.getByRole('checkbox', { name: /Remote/ }));
  fireEvent.click(screen.getByRole('checkbox', { name: /Local/ }));
  fireEvent.click(screen.getByRole('button', { name: 'Apply selection' }));
  expect(screen.queryByText('Selected project/store')).toBeNull();
  await advance(5100);
  expect(screen.getByText('Selected none')).toBeInTheDocument();
  expect(get).toHaveBeenCalledTimes(5);
});

test('changing scope during loading aborts obsolete network and container requests', async () => {
  const get = await renderMap();
  const requests = get.mock.calls.slice(1);
  expect(requests).toHaveLength(2);
  fireEvent.click(screen.getByRole('checkbox', { name: /Remote/ }));
  fireEvent.click(screen.getByRole('button', { name: 'Apply selection' }));
  await advance(10);
  requests.forEach(([, config]) => expect(config?.signal?.aborted).toBe(true));
  await advance(5100);
  expect(screen.queryByText('Selected project/store')).toBeNull();
  expect(
    screen.getByText('Select one or more environments to view the map.')
  ).toBeInTheDocument();
});
