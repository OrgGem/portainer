import type { Observed, ObservedRoute } from './observed';
import type { Traffic } from './trafficProjection';

// Configuration and HAProxy access logs are independent requests. A new
// deployment can reuse both the same backend ID and the same container.
export function matchesObservation(
  hostId: number,
  traffic: Traffic,
  observed: Observed
) {
  return (
    traffic.Installed &&
    hostId === observed.EndpointID &&
    traffic.Revision > 0 &&
    traffic.Revision === observed.Revision &&
    !!traffic.ContainerID &&
    traffic.ContainerID === observed.ContainerID
  );
}

export function hasSample(observed: Observed) {
  const seconds = observed.SampledAt - observed.From;
  return (
    (observed.Status === 'ok' || observed.Status === 'partial') &&
    Array.isArray(observed.Routes) &&
    observed.From > 0 &&
    seconds > 0 &&
    seconds <= observed.Window
  );
}

export function flowRate(count: number, observed: Observed) {
  if (
    !hasSample(observed) ||
    observed.Status === 'partial' ||
    observed.Truncated ||
    observed.Skipped > 0
  )
    return '—';
  if (!count) return '0';
  const rate = count / (observed.SampledAt - observed.From);
  if (rate < 0.001) return '<0.001';
  return rate.toFixed(rate < 0.01 ? 3 : 2);
}

function uniqueIDs<T extends { ID: string }>(rows: T[]) {
  const unique = new Map<string, T | undefined>();
  rows.forEach((row) => {
    unique.set(row.ID, unique.has(row.ID) ? undefined : row);
  });
  return unique;
}

// Never guess between duplicate routes, or use HTTP totals as TCP sessions.
export function matchedRoutes(traffic: Traffic, observed: Observed) {
  const result = new Map<string, ObservedRoute>();
  const rows = uniqueIDs(observed.Routes);
  uniqueIDs(traffic.Routes).forEach((rule, id) => {
    const row = rows.get(id);
    if (!id || !rule || !row) return;
    const tcp = rule.Kind === 'tcp_dedicated' || rule.Kind === 'tls_sni';
    if (row.TCP === tcp && Number.isSafeInteger(row.Count) && row.Count >= 0)
      result.set(id, row);
  });
  return result;
}

type Measurement = {
  row: ObservedRoute;
  source: string;
  coverage: string;
  rate: string;
  multipleListeners: boolean;
};

export type RouteActivity = {
  caption: string;
  message: string;
  measurement?: Measurement;
};

function timeSpan(seconds: number) {
  if (seconds % 3600 === 0) return `${seconds / 3600}h`;
  if (seconds % 60 === 0) return `${seconds / 60}m`;
  return `${seconds}s`;
}

export function routeActivity(
  hostId: number,
  traffic: Traffic,
  observed: Observed
) {
  const matches = matchesObservation(hostId, traffic, observed);
  const rows =
    matches && hasSample(observed)
      ? matchedRoutes(traffic, observed)
      : undefined;
  return function activity(rule: Traffic['Routes'][number]): RouteActivity {
    if (!matches)
      return {
        caption: 'Sample mismatch',
        message:
          'Refresh to match the environment, gateway and applied revision.',
      };
    const row = rows?.get(rule.ID);
    if (observed.Status === 'disabled' || row?.Enabled === false)
      return {
        caption: 'Logging off',
        message:
          'Enable access logging for this route in Traffic to measure activity.',
      };
    if (!row)
      return {
        caption: 'No sample',
        message:
          'No matching HAProxy access log sample is available. Refresh to retry.',
      };
    const rate = flowRate(row.Count, observed);
    const partial = rate === '—';
    const span = timeSpan(observed.SampledAt - observed.From);
    const source = `HAProxy access logs · ${new Date(observed.From * 1000).toLocaleString()} – ${new Date(observed.SampledAt * 1000).toLocaleTimeString()}`;
    const coverage = [
      span + ' of ' + timeSpan(observed.Window),
      partial && 'Partial',
      observed.Truncated && 'Truncated',
      observed.Skipped > 0 && `${observed.Skipped} skipped`,
    ]
      .filter(Boolean)
      .join(' · ');
    const unit = row.TCP ? 'sessions' : 'req';
    return {
      caption: row.Count
        ? `${partial ? 'Partial' : 'Observed'} · ${row.Count} ${unit} / ${span}`
        : `No entries · ${span}`,
      message: `${source} · ${coverage}`,
      measurement: {
        source,
        coverage,
        rate,
        row,
        multipleListeners: !!(rule.Port && rule.HTTPSPort),
      },
    };
  };
}
