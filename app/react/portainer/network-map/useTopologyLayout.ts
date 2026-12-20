import { useEffect, useMemo, useState } from 'react';

import { get, set } from '@/react/hooks/useLocalStorage';

import {
  Layout,
  LayoutInput,
  autoLayout,
  applyPins,
  fallbackLayout,
  Point,
} from './topologyLayout';
import type { TopologyEdge } from './topology';
import { stackKey, VisibleNode } from './topologyView';

type Pins = LayoutInput['pins'];
type Preferences = Pick<LayoutInput, 'direction' | 'pins'> & {
  advanced: boolean;
};
const maxCoord = 100000;

function readPreferences(key: string): Preferences {
  const pins: Pins = {};
  try {
    const prefs = get<Preferences | null>(key, null);
    Object.entries(prefs?.pins || {}).forEach(([id, p]) => {
      if (
        p &&
        [p.x, p.y].every(
          (c) => Number.isFinite(c) && c >= 0 && c <= maxCoord
        ) &&
        (id.includes('/') || id.startsWith('stack:'))
      )
        pins[id] = p;
    });
    return {
      direction: prefs?.direction === 'DOWN' ? 'DOWN' : 'RIGHT',
      pins,
      advanced: prefs?.advanced !== false,
    };
  } catch {
    return { direction: 'RIGHT', pins: {}, advanced: true };
  }
}

export function usePositions(key: string) {
  const [prefs, setPrefs] = useState(() => readPreferences(key));
  const [history, setHistory] = useState<Preferences[]>([]);
  const [temporary, setTemporary] = useState(false);
  function save(value: Preferences) {
    setPrefs(value);
    try {
      set(key, value);
      setTemporary(false);
    } catch {
      setTemporary(true);
    }
  }
  function change(value: Preferences) {
    setHistory([...history.slice(-29), prefs]);
    save(value);
  }
  function pin(id: string, point?: Point) {
    const pins = { ...prefs.pins };
    if (point)
      pins[id] = {
        x: Math.min(maxCoord, Math.max(0, Math.round(point.x))),
        y: Math.min(maxCoord, Math.max(0, Math.round(point.y))),
      };
    else delete pins[id];
    change({ ...prefs, pins });
  }
  function undo() {
    if (!history.length) return;
    save(history[history.length - 1]);
    setHistory(history.slice(0, -1));
  }
  return {
    ...prefs,
    pin,
    undo,
    canUndo: history.length > 0,
    temporary,
    toggleLayout: () => change({ ...prefs, advanced: !prefs.advanced }),
    reset: () => change({ ...prefs, pins: {} }),
    rotate: () =>
      change({
        ...prefs,
        direction: prefs.direction === 'DOWN' ? 'RIGHT' : 'DOWN',
        pins: {},
      }),
  };
}

export function hostKey(n: VisibleNode) {
  return `env:${n.host.Id}`;
}

// A refresh may change health and IPs without changing the layout. Compare
// only topology, not object identity, before starting a new layout worker.
export function useTopologyLayout(
  nodes: VisibleNode[],
  edges: TopologyEdge[],
  grouped: boolean,
  { direction, pins, advanced }: Preferences
) {
  const signature = JSON.stringify({
    nodes: nodes
      .map((n) => ({
        key: n.key,
        host: hostKey(n),
        group: grouped && !n.folded ? stackKey(n) : undefined,
      }))
      .sort((a, b) => a.key.localeCompare(b.key)),
    edges: edges.map((e, i) => ({
      key: `link:${i}`,
      from: e.from.key,
      to: e.to.key,
    })),
    direction,
    pins: {},
  });
  const input = useMemo<LayoutInput>(() => JSON.parse(signature), [signature]);
  const [result, setResult] = useState<{
    input: LayoutInput;
    layout?: Layout;
  }>();
  const ready = result?.input === input;
  useEffect(() => {
    if (!advanced) return undefined;
    const controller = new AbortController();
    async function arrange() {
      try {
        const layout = await autoLayout(input, controller.signal);
        if (!controller.signal.aborted) setResult({ input, layout });
      } catch {
        if (!controller.signal.aborted) setResult({ input });
      }
    }
    const timer = window.setTimeout(arrange, 100);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [input, advanced]);
  const auto = advanced && ready ? result?.layout : undefined;
  const base = useMemo(() => auto || fallbackLayout(input), [auto, input]);
  const layout = useMemo(
    () => applyPins({ ...input, pins }, base),
    [input, pins, base]
  );
  return {
    layout,
    base,
    loading: advanced && !ready,
    fallback: advanced && ready && !auto,
  };
}
