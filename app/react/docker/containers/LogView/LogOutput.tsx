import clsx from 'clsx';
import { memo, ReactNode, Ref } from 'react';

import type { LogRow } from './toLogRows';
import styles from './LogView.module.css';

type Props = {
  rows: LogRow[];
  selected: Set<string>;
  wrapLines: boolean;
  showTimestamps: boolean;
  keyword: string;
  emptyMessage: string;
  onToggle(key: string): void;
  outputRef: Ref<HTMLPreElement>;
};

type LineProps = Pick<Props, 'showTimestamps' | 'keyword' | 'onToggle'> & {
  row: LogRow;
  selected: boolean;
};

const LogLine = memo(
  ({ row, selected, showTimestamps, keyword, onToggle }: LineProps) => (
    <div className={clsx('line', styles.line)}>
      {row.gap && (
        <div className={styles.gap} aria-hidden>
          ⋯
        </div>
      )}
      {/* eslint-disable-next-line jsx-a11y/click-events-have-key-events, jsx-a11y/no-noninteractive-element-interactions */}
      <p
        className={clsx('inner_line', {
          line_selected: selected,
          [styles.match]: row.match,
        })}
        onClick={() => {
          // Dragging over text to copy it must not select the line.
          if (!window.getSelection()?.toString()) {
            onToggle(row.key);
          }
        }}
      >
        {showTimestamps && row.time && (
          <span className={styles.time}>{row.time} </span>
        )}
        {row.spans.map((span, i) => (
          <span
            key={i}
            style={{
              color: span.fgColor,
              backgroundColor: span.bgColor,
              fontWeight: span.fontWeight,
            }}
          >
            {mark(span.text, keyword)}
          </span>
        ))}
        {row.truncated && (
          <span className={styles.cut}> … line cut at 64 KB</span>
        )}
      </p>
    </div>
  ),
  // A key always stands for the same log line, so only its surroundings matter.
  (a, b) =>
    a.selected === b.selected &&
    a.showTimestamps === b.showTimestamps &&
    a.keyword === b.keyword &&
    a.onToggle === b.onToggle &&
    a.row.gap === b.row.gap &&
    a.row.match === b.row.match &&
    a.row.truncated === b.row.truncated &&
    a.row.text === b.row.text
);

LogLine.displayName = 'LogLine';

function mark(text: string, keyword: string) {
  if (!keyword) {
    return text;
  }

  const lower = text.toLowerCase();
  const parts: ReactNode[] = [];
  let from = 0;
  for (
    let at = lower.indexOf(keyword);
    at >= 0;
    at = lower.indexOf(keyword, from)
  ) {
    parts.push(text.slice(from, at));
    from = at + keyword.length;
    parts.push(<mark key={at}>{text.slice(at, from)}</mark>);
  }
  parts.push(text.slice(from));

  return parts;
}

export function LogOutput({
  rows,
  selected,
  wrapLines,
  showTimestamps,
  keyword,
  emptyMessage,
  onToggle,
  outputRef,
}: Props) {
  // An excluded keyword cannot appear in the lines, so there is nothing to mark.
  const marked = keyword.startsWith('!') ? '' : keyword.toLowerCase();

  return (
    <pre
      ref={outputRef}
      className={clsx('log_viewer', styles.output, { wrap_lines: wrapLines })}
      data-cy="container-log-output"
    >
      {rows.map((row) => (
        <LogLine
          key={row.key}
          row={row}
          selected={selected.has(row.key)}
          showTimestamps={showTimestamps}
          keyword={marked}
          onToggle={onToggle}
        />
      ))}
      {!rows.length && <p className="inner_line">{emptyMessage}</p>}
    </pre>
  );
}
