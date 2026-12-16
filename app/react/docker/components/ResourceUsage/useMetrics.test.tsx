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
    view.unmount();
  } finally {
    vi.restoreAllMocks();
    vi.useRealTimers();
  }
});
