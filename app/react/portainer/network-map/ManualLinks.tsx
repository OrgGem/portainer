import { useState } from 'react';

import { get, set } from '@/react/hooks/useLocalStorage';

import { LocalLink, Resource } from './graph';
import styles from './NetworkMap.module.css';

function readLinks(key: string): LocalLink[] {
  try {
    const stored = get<LocalLink[]>(key, []);
    if (!Array.isArray(stored)) return [];
    const seen = new Set<string>();
    const valid: LocalLink[] = [];
    stored.forEach((l) => {
      if (
        !l ||
        typeof l.from !== 'string' ||
        typeof l.to !== 'string' ||
        typeof l.label !== 'string'
      )
        return;
      const label = l.label.trim();
      if (!l.from || !l.to || l.from === l.to || !label) return;
      const id = `${l.from}:${l.to}:${label}`;
      if (seen.has(id)) return;
      seen.add(id);
      valid.push({ from: l.from, to: l.to, label });
    });
    return valid;
  } catch {
    return [];
  }
}

export function useManualLinks(userId: number) {
  const key = `network-map.${window.location.pathname}.${userId}`;
  const [links, setLinks] = useState(() => readLinks(key));
  const [unsaved, setUnsaved] = useState(false);
  function update(next: LocalLink[]) {
    setLinks(next);
    try {
      set(key, next);
      setUnsaved(false);
    } catch {
      setUnsaved(true);
    }
  }
  return { links, update, unsaved };
}

export function ManualLinks({
  nodes,
  selected,
  links,
  update,
}: {
  nodes: Resource[];
  selected?: Resource;
  links: LocalLink[];
  update: (links: LocalLink[]) => void;
}) {
  const [from, setFrom] = useState(selected?.key || '');
  const [to, setTo] = useState('');
  const [label, setLabel] = useState('');
  const names = new Map(
    nodes.map((n) => [
      n.key,
      `${n.host.Name} #${n.host.Id} / ${n.kind} / ${n.name}`,
    ])
  );
  const valid =
    names.has(from) &&
    names.has(to) &&
    from !== to &&
    label.trim() &&
    !links.some(
      (l) => l.from === from && l.to === to && l.label === label.trim()
    );
  const choices = Array.from(names, ([id, name]) => (
    <option key={id} value={id}>
      {name}
    </option>
  ));

  return (
    <section className={styles.editor}>
      <strong>Manual links</strong>
      <p>
        Saved in this browser for your account. These notes do not change Docker
        networking. Recreated resources need new links.
      </p>
      <form
        className={styles.controls}
        onSubmit={(e) => {
          e.preventDefault();
          if (valid) {
            update([...links, { from, to, label: label.trim() }]);
            setLabel('');
          }
        }}
      >
        <label>
          From
          <select value={from} onChange={(e) => setFrom(e.target.value)}>
            <option value="">Choose source</option>
            {choices}
          </select>
        </label>
        <label>
          To
          <select value={to} onChange={(e) => setTo(e.target.value)}>
            <option value="">Choose target</option>
            {choices}
          </select>
        </label>
        <label>
          Link name
          <input
            value={label}
            placeholder="PostgreSQL · 5432"
            maxLength={80}
            onChange={(e) => setLabel(e.target.value)}
          />
        </label>
        <button type="submit" disabled={!valid} className={styles.primary}>
          Add link
        </button>
      </form>
      {links.map((l) => {
        const duplicateLabel =
          links.filter((other) => other.label === l.label).length > 1;
        const fromLabel = names.get(l.from) || 'Source unavailable';
        const toLabel = names.get(l.to) || 'Target unavailable';
        return (
          <div className={styles.bar} key={`${l.from}:${l.to}:${l.label}`}>
            <strong>{l.label}</strong>
            <span>
              {fromLabel} → {toLabel}
            </span>
            <button
              type="button"
              aria-label={
                duplicateLabel
                  ? `Remove ${l.label} (${fromLabel} to ${toLabel})`
                  : `Remove ${l.label}`
              }
              onClick={() => update(links.filter((x) => x !== l))}
            >
              Remove
            </button>
          </div>
        );
      })}
    </section>
  );
}
