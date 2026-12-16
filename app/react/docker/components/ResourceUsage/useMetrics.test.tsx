import { act, render } from '@testing-library/react';
import { vi } from 'vitest';

import axios from '@/portainer/services/axios/axios';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { useMetrics } from './useMetrics';

function Reader() {
  useMetrics(1, true, 500);
  return null;
}

test('waits at least 30 seconds after a slow response across remounts, visibility and focus', async () => {
  vi.useFakeTimers();
  const get = vi.spyOn(axios, 'get').mockImplementation(async () => {
    await new Promise<void>((resolve) => {
      setTimeout(resolve, 8000);
    });
    return { data: {} } as Awaited<ReturnType<typeof axios.get>>;
  });
  const visible = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
  const View = withTestQueryProvider(Reader);
  async function advance(ms: number) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  }
  try {
    const mounted = render(<View />);
    await advance(8010);
    expect(get).toHaveBeenCalledTimes(1);
    mounted.unmount();
    const next = render(<View />);
    window.dispatchEvent(new Event('focus'));
    window.dispatchEvent(new Event('online'));
    await advance(29989);
    expect(get).toHaveBeenCalledTimes(1);
    await advance(2);
    expect(get).toHaveBeenCalledTimes(2);
    await advance(8010);
    visible.mockReturnValue(true);
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await advance(61000);
    expect(get).toHaveBeenCalledTimes(2);
    visible.mockReturnValue(false);
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await advance(1);
    expect(get).toHaveBeenCalledTimes(3);
    next.unmount();
  } finally {
    vi.restoreAllMocks();
    vi.useRealTimers();
  }
});

test('hiding the tab cancels queued samples without wiping data or triggering backoff', async () => {
  vi.useFakeTimers();
  let calls = 0;
  const get = vi.spyOn(axios, 'get').mockImplementation(async (url) => {
    calls += 1;
    await new Promise<void>((resolve) => {
      setTimeout(resolve, url.includes('/endpoints/7/') ? 100 : 5000);
    });
    return { data: { sampledAt: `sample-${calls}` } } as Awaited<
      ReturnType<typeof axios.get>
    >;
  });
  const visible = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
  function Multi() {
    useMetrics(1, true, 30000);
    useMetrics(2, true, 30000);
    useMetrics(3, true, 30000);
    useMetrics(4, true, 30000);
    useMetrics(5, true, 30000);
    useMetrics(6, true, 30000);
    const q = useMetrics<{ sampledAt: string }>(7, true, 30000);
    return (
      <div
        data-cy="probe"
        data-error={String(q.isError)}
        data-sampled={q.data?.sampledAt || ''}
      />
    );
  }
  const View = withTestQueryProvider(Multi);
  async function advance(ms: number) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  }
  try {
    const view = render(<View />);
    function probe() {
      return view.getByTestId('probe');
    }
    // Let initial 7 requests finish (6 active + 1 queued).
    await advance(5200);
    expect(probe()).toHaveAttribute('data-error', 'false');
    const saved = probe().getAttribute('data-sampled');
    expect(saved).toMatch(/^sample-/);

    // Trigger next cycle: first 6 occupy queue slots, 7th queues behind them.
    await advance(30050);
    // Hide the tab while 7th is still queued.
    visible.mockReturnValue(true);
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await advance(5200);

    // Must not transition into error or discard previous cached data.
    expect(probe()).toHaveAttribute('data-error', 'false');
    expect(probe()).toHaveAttribute('data-sampled', saved || '');
    expect(get).toHaveBeenCalled();

    // Restoring tab visibility must NOT be wedged in fetchStatus='fetching' and must poll again.
    const callsBeforeShow = get.mock.calls.length;
    visible.mockReturnValue(false);
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await advance(36000);
    expect(get.mock.calls.length).toBeGreaterThan(callsBeforeShow);
    expect(probe()).toHaveAttribute('data-error', 'false');
    // Unmount and flush in-flight mock timers so module-level concurrency slots release cleanly.
    view.unmount();
    await advance(6000);
  } finally {
    vi.restoreAllMocks();
    vi.useRealTimers();
  }
});

test('recovers cleanly when enabled toggles false -> true mid-flight without wedging isFetching', async () => {
  vi.useFakeTimers();
  let calls = 0;
  vi.spyOn(axios, 'get').mockImplementation(
    async (_url, config) =>
      new Promise((resolve, reject) => {
        calls += 1;
        const n = calls;
        const timer = setTimeout(() => {
          resolve({
            data: { sampledAt: `sample-${n}` },
          } as Awaited<ReturnType<typeof axios.get>>);
        }, 4000);
        config?.signal?.addEventListener?.('abort', () => {
          clearTimeout(timer);
          reject(new DOMException('Aborted', 'AbortError'));
        });
      })
  );
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);

  function Toggle({ enabled }: { enabled: boolean }) {
    const q = useMetrics<{ sampledAt: string }>(99, enabled, 30000);
    return (
      <div
        data-cy="toggle-probe"
        data-fetching={String(q.isFetching)}
        data-error={String(q.isError)}
        data-sampled={q.data?.sampledAt || ''}
      />
    );
  }
  const Wrapped = withTestQueryProvider(Toggle);
  async function advance(ms: number) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  }
  try {
    const view = render(<Wrapped enabled />);
    function probe() {
      return view.getByTestId('toggle-probe');
    }
    await advance(500);
    expect(probe()).toHaveAttribute('data-fetching', 'true');

    // Scroll out / switch tab while request is in-flight.
    view.rerender(<Wrapped enabled={false} />);
    await advance(50);
    expect(probe()).toHaveAttribute('data-fetching', 'false');
    expect(probe()).toHaveAttribute('data-error', 'false');

    // Scroll back in / switch tab back -> must fetch and complete cleanly!
    view.rerender(<Wrapped enabled />);
    await advance(4100);
    expect(probe()).toHaveAttribute('data-fetching', 'false');
    expect(probe()).toHaveAttribute('data-error', 'false');
    expect(probe()).toHaveAttribute('data-sampled', 'sample-2');
    view.unmount();
  } finally {
    vi.restoreAllMocks();
    vi.useRealTimers();
  }
});
