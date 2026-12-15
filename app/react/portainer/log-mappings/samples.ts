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

export type LogSample = Required<LogexportSample>;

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
      return String(metadata.message);
  }
}

// Match the fixed Common / Combined prefix used by logexport.accessPattern.
const access =
  /^([0-9A-Fa-f:.]+) \S+ \S+ \[[^\]]+\] "([A-Z]+) ([^?\s"]+)(?:\?[^\s"]*)? (HTTP\/[0-9.]+)" ([0-9]{3}) ([0-9]+|-)(?: |$)/;

function sampleLine(line: string, parser: string): LogSample | null {
  const base = { ...metadata, level: null, message: null };
  const textSample: LogSample = {
    Parser: 'text',
    Limited: false,
    Fields: { ...base, message: redactValue(line) },
  };
  if (parser === 'text' || parser === 'access') {
    const parts = access.exec(line);
    if (parts) {
      const [, ip, method, path, protocol, status, bytes] = parts;
      return {
        Parser: 'access',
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
    if (!line.trimStart().startsWith('{')) return textSample;
  }
  let obj: unknown;
  try {
    obj = JSON.parse(line);
  } catch {
    return parser === 'text' ? textSample : null;
  }
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) {
    return parser === 'text' ? textSample : null;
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
