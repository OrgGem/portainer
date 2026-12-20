import type { LogexportSample } from '@api/types.gen';

import {
  example,
  field,
  Field,
  metadata,
  postgresExample,
  projectPostgres,
  redactValue,
  sensitivePath,
  validKey,
} from './format';

export type LogSample = Required<Omit<LogexportSample, 'Raw'>> & {
  Raw?: string;
};

export type SampleBatch = { Samples: LogSample[]; Skipped: number };

const accessExample =
  '203.0.113.8 - - [14/Dec/2026:10:21:36 +0000] "GET /orders HTTP/1.1" 200 642 "-" "Example"';

export function sampleExample(parser: string) {
  switch (parser) {
    case 'access':
      return accessExample;
    case 'postgres':
      return postgresExample;
    case 'json':
      return example;
    default:
      return '2026-12-20T08:15:22Z INFO checkout client_ip=203.0.113.8 order=842 status=201 duration_ms=34 region="asia pacific"';
  }
}

// Match the fixed Common / Combined prefix used by logexport.accessPattern.
const access =
  /^([0-9A-Fa-f:.]+) \S+ \S+ \[[^\]]+\] "([A-Z]+) ([^?\s"]+)(?:\?[^\s"]*)? (HTTP\/[0-9.]+)" ([0-9]{3}) ([0-9]+|-)(?: |$)/;

// Keep pasted log discovery in sync with logexport/text.go and the Vector
// transform. Explicit assignments win over inferred values and earlier pairs.
const textLimit = 8192;
const textStamp =
  /^\[?(\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:?\d\d)?)/;
const severity =
  /(?:^|[ \t\[|])(TRACE|DEBUG|INFO|NOTICE|WARN(?:ING)?|ERROR|CRITICAL|FATAL|PANIC)(?:$|[ \t\]:|])/i;
const address = /(?:^|[ \t])((?:[0-9]{1,3}\.){3}[0-9]{1,3})(?:$|[ \t:])/;
const textPair =
  /(?:^|[ \t,])([A-Za-z_][A-Za-z0-9_.-]{0,63})=("(?:[^"\\\r\n]|\\.)*"|'[^'\r\n]*'|[^"' \t,\r\n]+)/g;
function byteLength(line: string) {
  return new TextEncoder().encode(line).length;
}

function textFields(raw: string) {
  const fields: Record<string, string> = {};
  const line = redactValue(raw);
  const stamp = textStamp.exec(line)?.[1];
  const level = severity.exec(line)?.[1];
  const ip = address.exec(line)?.[1];
  if (stamp) fields['app.timestamp'] = stamp;
  if (level) fields['app.level'] = level;
  if (ip) fields['app.client_ip'] = ip;
  let count = 0;
  for (const [, name, value] of line.matchAll(textPair)) {
    if (count >= 64) break;
    count += 1;
    const key = name.replace(/[.-]/g, '_');
    if (validKey(key) && !sensitivePath.test(key)) {
      fields['app.' + key] = /^["']/.test(value) ? value.slice(1, -1) : value;
    }
  }
  return fields;
}

export function plainSample(
  line: string,
  context: Record<string, unknown>
): LogSample {
  const meta = Object.fromEntries(
    Object.entries(context).filter(([key]) => !key.startsWith('app.'))
  );
  const limited = byteLength(line) > textLimit;
  const fields = limited ? {} : textFields(line);
  const message = redactValue(line);
  return {
    Parser: 'text',
    Limited: limited,
    Fields: {
      ...meta,
      ...fields,
      level: fields['app.level'] ?? null,
      message:
        line.length >= 2 &&
        line.startsWith('"') &&
        line.endsWith('"') &&
        !message.endsWith('"')
          ? message + '"'
          : message,
    },
  };
}

function rawPreview(line: string) {
  if (byteLength(line) > textLimit) return undefined;
  return redactValue(line.replace(/\?[^\s"]+/g, '?[REDACTED]'));
}

function sampleLine(line: string, parser: string): LogSample | null {
  const base = { ...metadata, level: null, message: null };
  if (parser === 'text' || parser === 'access') {
    const parts = access.exec(line);
    if (parts) {
      const [, ip, method, path, protocol, status, bytes] = parts;
      return {
        Parser: 'access',
        Raw: parser === 'text' ? rawPreview(line) : undefined,
        Limited: false,
        Fields: {
          ...base,
          'app.client_ip': ip,
          'app.method': method,
          'app.path': path,
          'app.protocol': protocol,
          'app.status': status,
          'app.bytes': bytes,
        },
      };
    }
    if (parser === 'access') return null;
    if (!line.trimStart().startsWith('{')) return plainSample(line, base);
  }
  let obj: unknown;
  try {
    obj = JSON.parse(line);
  } catch {
    return parser === 'text' ? plainSample(line, base) : null;
  }
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) {
    return parser === 'text' ? plainSample(line, base) : null;
  }
  const fields: Record<string, unknown> = { ...base };
  let limited = false;
  let count = 0;
  function visit(record: object, prefix: string, depth: number) {
    Object.entries(record).forEach(([key, value]) => {
      if (
        !validKey(key) ||
        sensitivePath.test(key) ||
        Array.isArray(value) ||
        depth > 5 ||
        count >= 118
      ) {
        limited = true;
        return;
      }
      const path = prefix + '.' + key;
      if (value !== null && typeof value === 'object')
        visit(value, path, depth + 1);
      else {
        fields[path] = typeof value === 'string' ? redactValue(value) : value;
        if (fields[path] !== value) limited = true;
        count += 1;
      }
    });
  }
  visit(obj, 'app', 1);
  fields.message = fields['app.message'] ?? null;
  fields.level = fields['app.level'] ?? null;
  const projected = parser === 'postgres' ? projectPostgres(fields) : fields;
  if (!projected) return null;
  return {
    Parser: parser === 'postgres' ? 'postgres' : 'json',
    Fields: projected,
    Raw:
      parser === 'text' && !limited && !sensitivePath.test(line)
        ? rawPreview(line)
        : undefined,
    Limited: limited,
  };
}

export function parseSamples(text: string, parser: string): SampleBatch {
  const batch: SampleBatch = { Samples: [], Skipped: 0 };
  const lines = text.split(/\r?\n/).filter((l) => l.trim());
  if (lines.length > 1 && text.trimStart().startsWith('{')) {
    try {
      JSON.parse(text);
      lines.splice(0, lines.length, text);
    } catch {
      // Multiple JSON lines are parsed independently.
    }
  }
  batch.Skipped = Math.max(0, lines.length - 20);
  for (const line of lines.slice(0, 20)) {
    try {
      const event = sampleLine(line, parser);
      if (event) batch.Samples.push(event);
      else batch.Skipped += 1;
    } catch {
      batch.Skipped += 1;
    }
  }
  return batch;
}

export function clientAddress(key: string) {
  return /^app\.ip$|\.(?:client[_.]?ip|remote[_.]?(?:addr|address|host|ip)|real_?ip|source[_.]?ip|client_?addr)$/i.test(
    key
  );
}

// Never replace a customized name or duplicate an existing path.
export function includeFields(
  fields: Field[],
  keys: string[],
  event: LogSample
) {
  const result = [...fields];
  const used = new Set(fields.map((f) => f.Name));
  keys.forEach((key) => {
    if (
      sensitivePath.test(key) ||
      !key.startsWith('app.') ||
      !key.split('.').every(validKey)
    )
      return;
    const existing = result.findIndex((f) => f.Source === key);
    if (existing >= 0) {
      result[existing] = { ...result[existing], Enabled: true };
      return;
    }
    if (result.length >= 64) return;
    const item = field(key, event.Fields[key]);
    if (event.Parser === 'access' && ['app.status', 'app.bytes'].includes(key))
      item.Type = 'integer';
    if (clientAddress(key)) item.Name = 'client_ip';
    if (used.has(item.Name))
      item.Name = key
        .replace(/^app\./, '')
        .replaceAll('.', '_')
        .slice(0, 64);
    const base = item.Name;
    for (let n = 2; used.has(item.Name) || !validKey(item.Name); n += 1) {
      const suffix = '_' + n;
      item.Name = base.slice(0, 64 - suffix.length) + suffix;
    }
    result.push(item);
    used.add(item.Name);
  });
  return result;
}
