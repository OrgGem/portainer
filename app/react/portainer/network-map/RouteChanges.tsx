import { useState } from 'react';
import { ArrowRight, LocateFixed } from 'lucide-react';

import type { Host } from './graph';
import { ruleName, Traffic } from './trafficProjection';
import styles from './RouteChanges.module.css';

type Props = {
  host: Host;
  history: Traffic[];
  onSelect: (routeId: string) => void;
};
type Rule = Traffic['Routes'][number];
type Target = Rule['Targets'][number];

function socket(address: string, port: number) {
  return address.includes(':') ? `[${address}]:${port}` : `${address}:${port}`;
}

function targetText(t: Target) {
  if (t.StackID) {
    const role = t.Canary ? 'Canary' : 'Primary';
    return `${role} · #${t.StackID}/${t.CreationDate} · ${t.Service}:${t.Port} · ${t.Weight}%`;
  }
  return [
    socket(t.Address, t.Port),
    `weight ${t.Weight}`,
    t.Backup && 'backup',
    t.TLS && 'TLS',
  ]
    .filter(Boolean)
    .join(' · ');
}

function routeDetails(rule: Rule) {
  const tcp = rule.Kind === 'tcp_dedicated' || rule.Kind === 'tls_sni';
  const binding = [
    rule.Port && `${tcp ? 'TCP' : 'HTTP'} ${socket(rule.Address, rule.Port)}`,
    rule.HTTPSPort && `HTTPS ${socket(rule.Address, rule.HTTPSPort)}`,
    rule.Redirect && 'redirect',
    rule.Maintenance && 'maintenance',
    rule.AccessLog !== undefined &&
      (rule.AccessLog ? 'logging on' : 'logging off'),
  ]
    .filter(Boolean)
    .join(' · ');
  return [binding, ...rule.Targets.map(targetText)];
}

// Compare the same public fields that the diagram can display. The rendered
// backend ID carries route identity, even if labels or stack names repeat.
function changes(before: Traffic, after: Traffic) {
  const previous = new Map(before.Routes.map((rule) => [rule.ID, rule]));
  const next = new Map(after.Routes.map((rule) => [rule.ID, rule]));
  const ids = Array.from(new Set([...next.keys(), ...previous.keys()]));
  return ids.flatMap((id) => {
    const old = previous.get(id);
    const current = next.get(id);
    const route = current || old;
    if (!route) return [];
    const from = old ? routeDetails(old) : [];
    const to = current ? routeDetails(current) : [];
    const renamed = old && current && ruleName(old) !== ruleName(current);
    const kindChanged = old && current && old.Kind !== current.Kind;
    if (renamed || kindChanged) {
      from.unshift(`${old.Kind} · ${ruleName(old)}`);
      to.unshift(`${current.Kind} · ${ruleName(current)}`);
    }
    if (from.length === to.length && from.every((v, i) => v === to[i]))
      return [];
    const action = old ? (current ? 'Changed' : 'Removed') : 'Added';
    return [{ id, label: ruleName(route), from, to, action }];
  });
}

function option(revision: Traffic) {
  return (
    <option key={revision.Revision} value={revision.Revision}>
      #{revision.Revision}
      {revision.Created > 0 &&
        ` · ${new Date(revision.Created * 1000).toLocaleString()}`}
    </option>
  );
}

export function RouteChanges({ history, host, onSelect }: Props) {
  const [pair, setPair] = useState<number[]>();
  const name = `${host.Name} #${host.Id}`;
  const title = <strong>{name} · HAProxy revisions</strong>;
  if (history.length < 2)
    return (
      <div className={styles.panel}>
        {title}{' '}
        {history.length
          ? 'Only one applied revision is available.'
          : 'No applied revisions are available.'}
      </div>
    );
  // Follow the latest pair until the user picks a pair. If a selected revision
  // expires, always reset both endpoints of the comparison together.
  const manual =
    pair && pair.every((id) => history.some((h) => h.Revision === id));
  const from =
    history.find((h) => manual && h.Revision === pair[0]) || history[1];
  const to =
    history.find((h) => manual && h.Revision === pair[1]) || history[0];
  const rows = changes(from, to);
  const modeChanged = from.NetworkMode !== to.NetworkMode;
  return (
    <section
      aria-label={`HAProxy revisions for ${name}`}
      className={styles.panel}
    >
      <div className={styles.header}>
        {title}
        <label>
          From
          <select
            aria-label="From revision"
            value={from.Revision}
            onChange={(e) => {
              const id = Number(e.target.value);
              setPair([
                id,
                id < to.Revision ? to.Revision : history[0].Revision,
              ]);
            }}
          >
            {history.slice(1).map(option)}
          </select>
        </label>
        <ArrowRight size={14} aria-hidden />
        <label>
          To
          <select
            aria-label="To revision"
            value={to.Revision}
            onChange={(e) => {
              const id = Number(e.target.value);
              const index = history.findIndex((h) => h.Revision === id);
              setPair([
                from.Revision < id
                  ? from.Revision
                  : history[index + 1].Revision,
                id,
              ]);
            }}
          >
            {history.slice(0, -1).map(option)}
          </select>
        </label>
        {manual && (
          <button type="button" onClick={() => setPair(undefined)}>
            Latest pair
          </button>
        )}
      </div>
      {modeChanged && (
        <div>
          Network mode · {from.NetworkMode} → {to.NetworkMode}
        </div>
      )}
      {!!rows.length && (
        <div className={styles.scroll}>
          <table aria-label={`Route changes for ${name}`}>
            <thead>
              <tr>
                <th>Change</th>
                <th>Route</th>
                <th>Before · #{from.Revision}</th>
                <th>After · #{to.Revision}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={row.id}>
                  <td>
                    <span className={styles.badge} data-change={row.action}>
                      {row.action}
                    </span>
                  </td>
                  <td>
                    {to === history[0] && row.action !== 'Removed' ? (
                      <button
                        type="button"
                        onClick={() => onSelect(row.id)}
                        title="Show current route on map"
                        aria-label={`Show ${row.label} on map`}
                      >
                        <LocateFixed size={14} aria-hidden /> {row.label}
                      </button>
                    ) : (
                      row.label
                    )}
                  </td>
                  <td>
                    {row.from.length
                      ? row.from.map((line, index) => (
                          <div key={`${index}-${line}`}>{line}</div>
                        ))
                      : '—'}
                  </td>
                  <td>
                    {row.to.length
                      ? row.to.map((line, index) => (
                          <div key={`${index}-${line}`}>{line}</div>
                        ))
                      : '—'}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {!rows.length && !modeChanged && (
        <span>No routing changes in the displayed fields. </span>
      )}
      <span className={styles.caption}>
        Saved HAProxy configuration · {history.length} revisions · Active
        routes, listeners and targets only
      </span>
    </section>
  );
}
