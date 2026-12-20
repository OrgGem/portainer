import {
  Activity,
  Boxes,
  Database,
  FileText,
  History,
  Network,
  Route,
} from 'lucide-react';

import { layerNames, MapLayers, sources } from './useMapLayers';
import { ObservedTraffic } from './ObservedTraffic';
import { RouteChanges } from './RouteChanges';
import styles from './NetworkMap.module.css';

const icons = {
  stacks: Boxes,
  traffic: Route,
  observed: Activity,
  history: History,
  logs: FileText,
  storage: Database,
};

type Props = {
  controls: MapLayers;
  onSelect: (hostId: number, routeId: string) => void;
};

export function MapSources({ controls, onSelect }: Props) {
  const {
    active,
    needsStacks,
    needsTraffic,
    toggle,
    reset,
    reports,
    loading,
    error,
    seconds,
    setSeconds,
    sampling,
  } = controls;
  const observing = active.includes('observed');
  const changes = active.includes('history');
  return (
    <section className={styles.sources} aria-label="Data layers">
      <div className={styles.sourceBar}>
        <strong>
          <Network size={15} /> Data layers
        </strong>
        {sources.map((key) => {
          const Icon = icons[key];
          const required =
            (key === 'stacks' && needsStacks) ||
            (key === 'traffic' && needsTraffic);
          return (
            <button
              type="button"
              key={key}
              aria-label={layerNames[key]}
              aria-pressed={active.includes(key)}
              disabled={required}
              title={
                required ? 'Required to match the selected layers' : undefined
              }
              onClick={() => toggle(key)}
            >
              <Icon size={14} /> {layerNames[key]}
            </button>
          );
        })}
        {observing && (
          <label className={styles.observationWindow}>
            Window
            <select
              aria-label="Observation window"
              value={seconds}
              onChange={(e) => setSeconds(Number(e.target.value))}
            >
              <option value={60}>Last minute</option>
              <option value={300}>Last 5 minutes</option>
              <option value={900}>Last 15 minutes</option>
              <option value={3600}>Last hour</option>
            </select>
          </label>
        )}
        {!!active.length && (
          <button type="button" onClick={reset}>
            Clear layers
          </button>
        )}
        <span role="status">
          {loading ? 'Loading layers…' : 'Select a resource for monitoring'}
        </span>
      </div>
      {error && (
        <div role="alert">Unable to load layers. Refresh to retry.</div>
      )}
      {!!reports.length && (
        <div className={styles.coverage}>
          {reports.map(({ host, sampledAt, message, warning, denied }) => (
            <div key={host.Id} role={denied || warning ? 'alert' : undefined}>
              <strong>
                {host.Name} #{host.Id}
              </strong>{' '}
              {message}
              {!!warning && <strong> · Unavailable: {warning}</strong>}
              {!denied && !!sampledAt && (
                <span>
                  {' '}
                  · Snapshot {new Date(sampledAt * 1000).toLocaleTimeString()}
                </span>
              )}
            </div>
          ))}
        </div>
      )}
      {observing && (
        <ObservedTraffic
          reports={reports.filter(
            (r) => !r.denied && (!sampling || r.observed)
          )}
          onSelect={onSelect}
        />
      )}
      {changes &&
        reports.map(
          ({ host, history, denied }) =>
            !denied &&
            history && (
              <RouteChanges
                key={host.Id}
                host={host}
                history={history}
                onSelect={(id) => onSelect(host.Id, id)}
              />
            )
        )}
    </section>
  );
}
