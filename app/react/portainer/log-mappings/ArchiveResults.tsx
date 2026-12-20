import { useMemo, useState } from 'react';
import { format } from 'date-fns';
import { saveAs } from 'file-saver';
import { escapeRegExp } from 'lodash';
import { Copy, Download, Terminal } from 'lucide-react';

import { useCopy } from '@@/buttons/CopyButton/useCopy';

import styles from './ArchiveResults.module.css';

type Entry = {
  Timestamp: string;
  ContainerID: string;
  ContainerName: string;
  Stream: string;
  Line: string;
  Message?: string;
};

export type ArchivePage = {
  Entries: Entry[];
  Matched: number;
  Skipped: number;
  Scanned: number;
  Truncated: boolean;
  Partial: boolean;
  Files: number;
  Fields: {
    Time: boolean;
    ContainerID: boolean;
    ContainerName: boolean;
    Stream: boolean;
  };
};

// Limit the number of DOM nodes for frequent single-character matches.
// Keep every original character, even after the final highlight.
function highlight(line: string, pattern?: RegExp) {
  if (!pattern) return line;
  const spans = [];
  let start = 0;
  for (const match of line.matchAll(pattern)) {
    spans.push(
      line.slice(start, match.index),
      <mark key={match.index}>{match[0]}</mark>
    );
    start = match.index + match[0].length;
    if (spans.length >= 16) break;
  }
  return [...spans, line.slice(start)];
}

function localTime(value: string, exact: boolean) {
  const at = new Date(value);
  if (!Number.isFinite(at.getTime())) return 'Time unavailable';
  if (exact) return format(at, 'yyyy-MM-dd HH:mm:ss.SSS');
  const end = new Date(at.getTime() + 3600000);
  return `${format(at, 'yyyy-MM-dd HH:mm')}–${format(end, 'HH:mm')}`;
}

function emptyMessage(page: ArchivePage) {
  if (page.Partial) return 'No entries matched in the scanned portion.';
  if (!page.Files)
    return 'No archive files for this period. Try another time range or rule version.';
  if (page.Skipped && page.Scanned === page.Skipped)
    return 'No readable entries in the selected files.';
  return 'No entries match these filters. Try a wider time range or clear the search text.';
}

type Props = { page: ArchivePage; search: string };

export function ArchiveResults({ page, search }: Props) {
  const [wrap, setWrap] = useState(true);
  const [timestamps, setTimestamps] = useState(true);
  const [oldest, setOldest] = useState(false);
  const [raw, setRaw] = useState(false);
  const hasMessages = page.Entries.some((entry) => entry.Message);
  const rows = useMemo(() => {
    const pattern = search
      ? new RegExp(escapeRegExp(search), 'giu')
      : undefined;
    return page.Entries.map((entry, index) => {
      // A search can match only metadata or escaped text in the raw line.
      const message = entry.Message;
      const text =
        !raw && message && (!pattern || message.search(pattern) >= 0)
          ? message
          : entry.Line;
      return {
        entry,
        index,
        time: localTime(entry.Timestamp, page.Fields.Time),
        text,
        line: highlight(text, pattern),
      };
    });
  }, [page, search, raw]);
  const ordered = oldest ? [...rows].reverse() : rows;
  function lines() {
    return ordered.map(({ text }) => text).join('\n');
  }
  const { handleCopy, copiedSuccessfully } = useCopy(lines);
  function download() {
    const file = new Blob([lines(), '\n'], {
      type: 'text/plain;charset=utf-8',
    });
    saveAs(file, 'archived-logs.log');
  }
  return (
    <div className={styles.results}>
      {(page.Partial || page.Truncated || page.Skipped > 0) && (
        <div role="alert" className={styles.warning}>
          {page.Partial && (
            <div>
              Partial scan. The size, file or time limit was reached. Narrow the
              time range to check for more entries.
            </div>
          )}
          {page.Truncated && (
            <div>
              Results truncated. Some matching entries or long lines may be
              incomplete.
            </div>
          )}
          {page.Skipped > 0 && (
            <div>
              Skipped {page.Skipped.toLocaleString()} unreadable or incomplete{' '}
              {page.Skipped === 1 ? 'record' : 'records'}.
            </div>
          )}
        </div>
      )}
      <div className={styles.terminal}>
        <div className={styles.bar}>
          <div role="status" className={styles.summary}>
            <Terminal size={16} aria-hidden />
            <strong>{rows.length.toLocaleString()} shown</strong>
            <span>{page.Matched.toLocaleString()} matched</span>
            <span>{page.Scanned.toLocaleString()} scanned</span>
            <span>
              {page.Files.toLocaleString()}{' '}
              {page.Files === 1 ? 'file' : 'files'}
            </span>
          </div>
          {rows.length > 0 && (
            <div className={styles.controls}>
              <select
                aria-label="Log order"
                value={oldest ? 'oldest' : 'newest'}
                onChange={(event) => setOldest(event.target.value === 'oldest')}
              >
                <option value="newest">Newest first</option>
                <option value="oldest">Oldest first</option>
              </select>
              <label>
                <input
                  type="checkbox"
                  checked={wrap}
                  onChange={(e) => setWrap(e.target.checked)}
                />
                Wrap lines
              </label>
              <label>
                <input
                  type="checkbox"
                  checked={timestamps}
                  onChange={(e) => setTimestamps(e.target.checked)}
                />
                {page.Fields.Time ? 'Timestamps' : 'Hour ranges'}
              </label>
              {hasMessages && (
                <label title="Show full archived records">
                  <input
                    type="checkbox"
                    checked={raw}
                    onChange={(e) => setRaw(e.target.checked)}
                  />
                  Raw lines
                </label>
              )}
              <button
                type="button"
                aria-label={copiedSuccessfully ? 'Copied' : 'Copy'}
                title="Copy shown lines in display order"
                onClick={handleCopy}
              >
                <Copy size={14} aria-hidden />{' '}
                {copiedSuccessfully ? 'Copied' : 'Copy'}
              </button>
              <button
                type="button"
                aria-label="Download"
                title="Download shown lines in display order"
                onClick={download}
              >
                <Download size={14} aria-hidden /> Download
              </button>
            </div>
          )}
        </div>
        {rows.length ? (
          <div
            className={styles.logs}
            role="region"
            aria-label="Archived log lines"
            // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- Keyboard users need to scroll this region independently.
            tabIndex={0}
            data-wrap={wrap}
          >
            {ordered.map(({ entry, index, time, line }) => (
              <div className={styles.row} key={index}>
                <span className={styles.meta}>
                  {timestamps && (
                    <time dateTime={entry.Timestamp} title={entry.Timestamp}>
                      {time}
                    </time>
                  )}
                  {(entry.ContainerName || entry.ContainerID) && (
                    <span
                      className={styles.container}
                      title={[entry.ContainerName, entry.ContainerID]
                        .filter(Boolean)
                        .join(' · ')}
                    >
                      {entry.ContainerName || entry.ContainerID.slice(0, 12)}
                    </span>
                  )}
                  {entry.Stream && (
                    <span data-stream={entry.Stream}>{entry.Stream}</span>
                  )}
                </span>
                <span className={styles.line}>{line}</span>
              </div>
            ))}
          </div>
        ) : (
          <div className={styles.empty}>{emptyMessage(page)}</div>
        )}
      </div>
    </div>
  );
}
