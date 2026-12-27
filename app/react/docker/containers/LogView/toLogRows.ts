import type { ContainerlogsLine } from '@api/types.gen';

import { formatLine, type LineStyle } from '@/docker/helpers/logHelper';
import type { Span } from '@/docker/helpers/logHelper/types';

export type LogRow = {
  /** Stays the same for a line when newer lines push it up */
  key: string;
  time: string;
  text: string;
  spans: Span[];
  match: boolean;
  gap: boolean;
  truncated: boolean;
};

export function toLogRows(lines: ContainerlogsLine[]): LogRow[] {
  let style: LineStyle = {};
  const seen = new Map<string, number>();

  return lines.flatMap((line) => {
    if (line.gap) {
      style = {};
    }

    const id = `${line.time}|${line.stream}`;
    const occurrence = seen.get(id) ?? 0;
    seen.set(id, occurrence + 1);

    // A JSON line with a stack trace is shown on several rows.
    const formatted = formatLine(line.text, style);
    style = formatted.style;
    const rows = formatted.lines.length
      ? formatted.lines
      : [{ line: '', spans: [] }];

    return rows.map((row, i) => ({
      key: `${id}|${occurrence}|${i}`,
      time: i === 0 ? line.time : '',
      text: row.line,
      spans: row.spans,
      match: !!line.match && i === 0,
      gap: !!line.gap && i === 0,
      truncated: !!line.truncated && i === rows.length - 1,
    }));
  });
}
