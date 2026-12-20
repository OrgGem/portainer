import { afterEach, vi } from 'vitest';

import {
  applyPins,
  autoLayout,
  Box,
  fallbackLayout,
  Layout,
  LayoutInput,
  Point,
} from './topologyLayout';

const input: LayoutInput = {
  direction: 'RIGHT',
  nodes: [
    { key: 'api', host: 'env:1', group: '[1,"checkout"]' },
    { key: 'cache', host: 'env:1', group: '[1,"checkout"]' },
    { key: 'bridge', host: 'env:1' },
    { key: 'db', host: 'env:2', group: '[2,"data"]' },
  ],
  edges: [
    { key: 'dependency', from: 'api', to: 'cache' },
    { key: 'membership', from: 'api', to: 'bridge' },
    { key: 'label', from: 'api', to: 'db' },
  ],
  pins: {},
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

function enclosed(child: Box, parent: Box) {
  expect(child.x).toBeGreaterThan(parent.x);
  expect(child.y).toBeGreaterThanOrEqual(parent.y + 46);
  expect(child.x + child.width).toBeLessThan(parent.x + parent.width);
  expect(child.y + child.height).toBeLessThan(parent.y + parent.height);
}

function onBorder({ x, y }: Point, box: Box) {
  expect(x).toBeGreaterThanOrEqual(box.x);
  expect(x).toBeLessThanOrEqual(box.x + box.width);
  expect(y).toBeGreaterThanOrEqual(box.y);
  expect(y).toBeLessThanOrEqual(box.y + box.height);
  expect(
    x === box.x ||
      x === box.x + box.width ||
      y === box.y ||
      y === box.y + box.height
  ).toBe(true);
}

function verify(layout: Layout) {
  input.nodes.forEach(({ key, group, host }) => {
    const card = layout.nodes[key];
    expect(card.width).toBe(202);
    expect(card.height).toBe(80);
    enclosed(card, layout.groups[group || host]);
    if (group) enclosed(layout.groups[group], layout.groups[host]);
    expect(card.x + card.width).toBeLessThan(layout.width);
    expect(card.y + card.height).toBeLessThan(layout.height);
  });
  input.edges.forEach(({ key, from, to }) => {
    const points = layout.edges[key].split(' ').map((point) => {
      const [x, y] = point.slice(1).split(',').map(Number);
      return { x, y };
    });
    onBorder(points[0], layout.nodes[from]);
    onBorder(points[points.length - 1], layout.nodes[to]);
    points.forEach(({ x, y }, i) => {
      if (i) expect(x === points[i - 1].x || y === points[i - 1].y).toBe(true);
    });
  });
}

test('keeps stack and environment frames separate in either fallback orientation', () => {
  const right = fallbackLayout(input);
  const down = fallbackLayout({ ...input, direction: 'DOWN' });
  verify(right);
  verify(down);
  expect(right.groups['env:2'].x).toBeGreaterThan(
    right.groups['env:1'].x + right.groups['env:1'].width
  );
  expect(down.groups['env:2'].y).toBeGreaterThan(
    down.groups['env:1'].y + down.groups['env:1'].height
  );
  expect(fallbackLayout(input)).toEqual(right);
});

test('preserves pin anchors, resizes ancestors and reroutes without mutating the base layout', () => {
  const layout = fallbackLayout(input);
  const api = { x: 1475, y: 642 };
  const moved = applyPins({ ...input, pins: { api } }, layout);
  verify(moved);
  expect(moved.nodes.api).toMatchObject(api);
  expect(moved.nodes.cache).toEqual(layout.nodes.cache);
  expect(moved.edges.label).not.toBe(layout.edges.label);
  expect(applyPins(input, layout)).toEqual(fallbackLayout(input));
  expect(
    applyPins({ ...input, pins: { gone: api, api: { x: NaN, y: 4 } } }, layout)
  ).toBe(layout);
});

test('a drop on a sibling separates pinned cards while leaving other cards in place', () => {
  const layout = fallbackLayout(input);
  const { x, y } = layout.nodes.cache;
  const pinned = { ...input, pins: { api: { x, y }, bridge: { x, y } } };
  const moved = applyPins(pinned, layout);
  verify(moved);
  expect(moved.nodes.cache).toEqual(layout.nodes.cache);
  expect(moved.groups['env:2']).toEqual(layout.groups['env:2']);
  const cards = Object.values(moved.nodes);
  cards.forEach((a, i) =>
    cards.slice(i + 1).forEach((b) => {
      expect(
        Math.abs(a.x - b.x) >= a.width || Math.abs(a.y - b.y) >= a.height
      ).toBe(true);
    })
  );
  expect(Math.abs(moved.nodes.api.y - y)).toBe(92);
  expect(applyPins(pinned, layout)).toEqual(moved);
});

test('routes a link inside an aggregated service as a visible loop', () => {
  const layout = fallbackLayout({
    ...input,
    edges: [{ key: 'loop', from: 'api', to: 'api' }],
  });
  const [p, , , q] = layout.edges.loop.split(' ');
  expect(p.slice(1)).not.toBe(q.slice(1));
});

test('translates nested ELK routes from their containing group to absolute coordinates', async () => {
  // Exercise the same worker code as the browser through ELK's in-process adapter.
  const adapter = await vi.importActual<{ Worker: typeof Worker }>(
    'elkjs/lib/elk-worker.min.js'
  );
  const terminate = vi.fn();
  class InProcessWorker extends adapter.Worker {
    terminate = terminate;
  }
  vi.stubGlobal('Worker', InProcessWorker);
  const layout = await autoLayout(input, new AbortController().signal);
  verify(layout);
  expect(terminate).toHaveBeenCalledTimes(1);
  const moved = applyPins(
    { ...input, pins: { db: { x: 2400, y: 620 } } },
    layout
  );
  verify(moved);
  expect(moved.edges.dependency).toEqual(layout.edges.dependency);
  expect(moved.edges.membership).toEqual(layout.edges.membership);
  expect(moved.edges.label).not.toEqual(layout.edges.label);
});

test('aborting a layout releases the worker and discards the result', async () => {
  const abort = new AbortController();
  const terminate = vi.fn();
  vi.stubGlobal(
    'Worker',
    class {
      postMessage = vi.fn();
      terminate = terminate;
    }
  );
  const pending = autoLayout(input, abort.signal);
  abort.abort();
  await expect(pending).rejects.toMatchObject({ name: 'AbortError' });
  await expect(autoLayout(input, abort.signal)).rejects.toMatchObject({
    name: 'AbortError',
  });
  expect(terminate).toHaveBeenCalledTimes(1);
});

test('bounds layout time when the worker never responds', async () => {
  vi.useFakeTimers();
  const terminate = vi.fn();
  vi.stubGlobal(
    'Worker',
    class {
      postMessage = vi.fn();
      terminate = terminate;
    }
  );
  const pending = autoLayout(input, new AbortController().signal);
  vi.advanceTimersByTime(8000);
  await expect(pending).rejects.toThrow('timed out');
  expect(terminate).toHaveBeenCalledTimes(1);
});
