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
