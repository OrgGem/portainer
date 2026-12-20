import type {
  LogexportField,
  LogexportTemplate,
  LogexportFormat,
  LogexportDefinition,
  LogexportRule,
  LogexportConfig,
  LogexportRetentionPolicy,
  LogexportDestination,
  LogexportCondition,
  LogexportFilter,
  StacksLogEnvironment,
  StacksLogReplica,
  StacksLogMappingViews,
  StacksLogSearchSettings,
  StacksLogSource,
  StacksLogRow,
} from '@api/types.gen';

// The SDK covers multiple views. Require the fields the editor consumes
// only after discriminating the actual response at the API boundary.
export type Field = Required<LogexportField>;
export type Format = Required<Omit<LogexportFormat, 'Fields'>> & {
  Fields: Field[];
};
export type Template = Required<Omit<LogexportTemplate, 'Format'>> & {
  Format: Format;
};
export type FilterCondition = Required<LogexportCondition> & {
  Operator: 'equals' | 'contains' | 'regex';
};
export type LogFilter = Required<Omit<LogexportFilter, 'Conditions'>> & {
  Mode: 'AND' | 'OR';
  Conditions: FilterCondition[];
};
export type Definition = Required<
  Omit<LogexportDefinition, 'Filter' | 'Format' | 'ContainerIDs'>
> & { ContainerIDs?: string[]; Filter?: LogFilter; Format: Format };
export type Rule = Required<
  Omit<LogexportRule, 'Definition' | 'Previous' | 'EnabledBy' | 'EnabledAt'>
> & {
  EnabledBy?: number;
  Definition: Definition;
  Previous: Definition | null;
};
export type RetentionPolicy = Required<LogexportRetentionPolicy>;
export type Config = Pick<LogexportConfig, 'S3Bindings' | 'SearchBindings'> & {
  Retention?: Record<string, RetentionPolicy>;
  Version: number;
  Rules: Rule[];
  Templates: Template[];
  Destinations: Required<LogexportDestination>[];
};
export type Replica = Required<StacksLogReplica>;
export type Source = Required<
  Omit<StacksLogSource, 'Containers' | 'GrafanaURL'>
> & {
  GrafanaURL?: string;
  Containers: Replica[];
};
export type Environment = StacksLogEnvironment & { ID: number; Name: string };
export type Details = Environment & {
  Elasticsearch?: Required<StacksLogSearchSettings>;
  Search?: Required<StacksLogSearchSettings>;
  Global: boolean;
  Offline: boolean;
  Sources: Source[];
  Config: Config;
};
export type ArchiveVersion = {
  Version: number;
  Codec: string;
  Service: string;
  Fields: {
    Time: boolean;
    ContainerID: boolean;
    ContainerName: boolean;
    Stream: boolean;
  };
};
export type Row = Required<
  Omit<
    StacksLogRow,
    | 'ConditionCount'
    | 'FilterMode'
    | 'SyncState'
    | 'Environment'
    | 'Containers'
    | 'ArchiveVersions'
  >
> &
  Pick<StacksLogRow, 'ConditionCount' | 'FilterMode' | 'SyncState'> & {
    Environment: Environment;
    ArchiveVersions?: ArchiveVersion[];
    Containers: Replica[];
  };
type Inventory = Pick<StacksLogMappingViews, 'Global'> & {
  Environments: Environment[];
  Items: Row[];
  Templates: Template[];
  Total: number;
  ContainerCount: number;
};

function isConfig(data?: LogexportConfig): data is Config {
  return (
    !!data &&
    Number.isInteger(data.Version) &&
    Array.isArray(data.Destinations) &&
    Array.isArray(data.Templates) &&
    Array.isArray(data.Rules) &&
    data.Rules.every(
      (rule) =>
        rule.ID &&
        rule.Definition?.DestinationID &&
        rule.Definition.Format &&
        (data.SearchBindings?.[rule.Definition.DestinationID] ||
          Array.isArray(rule.Definition.Format.Fields))
    )
  );
}
export function mappingConfig(data: LogexportConfig) {
  if (!isConfig(data)) throw new Error('Invalid log mapping response');
  return data;
}
function isDetails(data: StacksLogMappingViews): data is Details {
  return (
    !!data.ID &&
    !!data.Name &&
    isConfig(data.Config) &&
    Array.isArray(data.Sources) &&
    data.Sources.every(
      (s) => s.ID && Array.isArray(s.Containers) && Array.isArray(s.Services)
    ) &&
    [data.Search, data.Elasticsearch].every(
      (target) => !target || (target.Name && target.Binding)
    )
  );
}
export function mappingDetails(data: StacksLogMappingViews) {
  if (!isDetails(data)) throw new Error('Missing log mapping details');
  return data;
}
function isInventory(data: StacksLogMappingViews): data is Inventory {
  return (
    Array.isArray(data.Environments) &&
    Array.isArray(data.Templates) &&
    Number.isInteger(data.Total) &&
    Number.isInteger(data.ContainerCount) &&
    Array.isArray(data.Items) &&
    data.Items.every(
      (item) =>
        item.ID && item.Environment?.ID && Array.isArray(item.Containers)
    )
  );
}
export function mappingInventory(data: StacksLogMappingViews) {
  if (!isInventory(data)) throw new Error('Missing log mapping inventory');
  return data;
}

export const metadata: Record<string, unknown> = {
  timestamp: '2026-12-13T15:04:28.193Z',
  environment: 'production',
  stack: 'payment',
  service: 'api',
  container_name: 'payment-api-1',
  container_id: 'a82c7c4ef120',
  stream: 'stdout',
  message: 'Order "123", processed',
  level: 'info',
  git_commit: 'e7182eb7b50f',
};
export const gatewayExample = JSON.stringify(
  {
    client_ip: '203.0.113.8',
    method: 'GET',
    path: '/orders',
    status: 200,
    bytes: 642,
    duration_ms: 12,
    target: '7/111/web',
    backend: 'be_ae23252c11be450b',
  },
  null,
  2
);
export const example = JSON.stringify(
  {
    client: { ip: '203.0.113.8' },
    message: 'Order processed',
    level: 'info',
    http: { method: 'POST', path: '/orders', status: 201 },
    duration_ms: 42.7,
    success: true,
    request_id: 'req_3824',
  },
  null,
  2
);
export function validKey(key: string) {
  return (
    /^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(key) &&
    !['constructor', 'prototype', '__proto__'].includes(key)
  );
}
export function readSample(input: string) {
  const data = { ...metadata };
  function walk(obj: unknown, prefix: string, depth: number) {
    if (!obj || Array.isArray(obj) || typeof obj !== 'object' || depth > 5)
      throw Error('Use a JSON object up to five levels deep, without arrays.');
    Object.entries(obj).forEach(([key, value]) => {
      if (!validKey(key))
        throw Error('Use letters, digits and underscores in sample keys.');
      const path = `${prefix}.${key}`;
      if (value !== null && typeof value === 'object')
        walk(value, path, depth + 1);
      else data[path] = value;
    });
  }
  walk(JSON.parse(input), 'app', 1);
  data.message = data['app.message'] ?? null;
  data.level = data['app.level'] ?? null;
  return data;
}
export function field(Source: string, value?: unknown): Field {
  let Type = 'string';
  if (Source === 'timestamp' || Source === 'app.datetime') Type = 'timestamp';
  else if (
    typeof value === 'string' &&
    /^\d{4}-\d{2}-\d{2}T/.test(value) &&
    convert(value, 'timestamp')
  )
    Type = 'timestamp';
  else if (typeof value === 'number')
    Type = Number.isSafeInteger(value) ? 'integer' : 'number';
  else if (typeof value === 'boolean') Type = 'boolean';
  return {
    Source,
    Name: Source.split('.').pop() || '',
    Type,
    Enabled: true,
    Default: '',
  };
}
function preset(
  ID: string,
  Name: string,
  Codec: string,
  keys: string
): Template {
  const data = readSample(ID === 'haproxy' ? gatewayExample : example);
  return {
    ID,
    Name,
    SourceID: '',
    Format: {
      Codec,
      Separator: ',',
      Fields: keys.split(' ').map((key) => field(key, data[key])),
    },
  };
}
export const containerArchive = preset(
  'container-archive',
  'Container archive JSON',
  'JSONL',
  'timestamp container_id container_name service stream level message'
);

export const presets = [
  preset(
    'application',
    'Application JSON',
    'JSONL',
    'timestamp environment stack service level message'
  ),
  preset(
    'http',
    'HTTP Access',
    'CSV',
    'timestamp service app.http.method app.http.path app.http.status app.duration_ms'
  ),
  preset('compact', 'Compact CSV', 'CSV', 'timestamp service level message'),
  preset(
    'deployment',
    'Deployment JSON',
    'JSONL',
    'timestamp stack service container_name git_commit level message'
  ),
  preset(
    'tabular',
    'Tabular TSV',
    'TSV',
    'timestamp container_name stream message'
  ),
  preset(
    'postgres',
    'PostgreSQL queries',
    'JSONL',
    'app.datetime app.event_action app.query_string app.status app.user'
  ),
  {
    ID: 'access',
    Name: 'Nginx / Apache access',
    SourceID: '',
    Format: {
      Codec: 'JSONL',
      Separator: ',',
      Fields: [
        'timestamp',
        'app.client_ip',
        'app.method',
        'app.path',
        'app.status',
        'app.bytes',
      ].map((k) =>
        field(k, k === 'app.status' || k === 'app.bytes' ? 0 : undefined)
      ),
    },
  },
  preset(
    'haproxy',
    'HAProxy access',
    'JSONL',
    'timestamp app.client_ip app.method app.path app.status app.bytes app.duration_ms app.target app.backend'
  ),
  containerArchive,
  preset('raw-text', 'Raw text', 'LOG', 'message'),
];

export function selectLogField(format: Format, index: number): Format {
  return {
    ...format,
    Codec: 'LOG',
    Fields: format.Fields.map((f, i) =>
      i === index
        ? { ...f, Enabled: true, Type: 'string' }
        : { ...f, Enabled: false }
    ),
  };
}

export function changeCodec(format: Format, Codec: string): Format {
  if (Codec !== 'LOG') return { ...format, Codec };
  if (!format.Fields.length)
    return { ...format, Codec, Fields: [field('message')] };
  // Keep an existing single string mapping. Otherwise prefer message content
  // over metadata, even when the previous format had disabled that row.
  const enabled = format.Fields.filter((f) => f.Enabled);
  if (enabled.length === 1 && enabled[0].Type === 'string')
    return selectLogField(format, format.Fields.indexOf(enabled[0]));
  const choice =
    enabled.find((f) => f.Source === 'message') ??
    enabled.find((f) => f.Source === 'app.message') ??
    format.Fields.find(
      (f) => f.Source === 'message' || f.Source === 'app.message'
    ) ??
    enabled.find((f) => f.Type === 'string') ??
    enabled[0] ??
    format.Fields[0];
  return selectLogField(format, format.Fields.indexOf(choice));
}

// The collector partitions a stack archive by service. Identifying a replica
// requires Docker metadata even when an application uses the same output name.
export function withSearchFields(fields: Field[], stack: boolean) {
  const sources = stack ? ['timestamp', 'container_id'] : ['timestamp'];
  return sources.reduce((result, source) => {
    const item = field(source);
    function matches(f: Field) {
      return f.Source === source && f.Type === item.Type;
    }
    if (result.some((f) => f.Enabled && matches(f))) return result;
    const saved = result.find(matches);
    if (saved && !result.some((f) => f.Enabled && f.Name === saved.Name)) {
      return result.map((f) => (f === saved ? { ...f, Enabled: true } : f));
    }
    for (let i = 2; result.some((f) => f.Name === item.Name); i += 1)
      item.Name = `${source}_${i}`;
    return [...result, item];
  }, fields);
}

export const postgresExample = JSON.stringify(
  {
    timestamp: '2026-12-13 07:30:53.157 UTC',
    remote_host: '203.0.113.10',
    dbname: 'review',
    user: 'app_a',
    application_name: 'app-a',
    ps: 'SELECT',
    error_severity: 'LOG',
    message:
      'duration: 0.245 ms  statement: SELECT owner_name, hits FROM counters WHERE owner_name = current_user;',
  },
  null,
  2
);

export function readPostgresSample(input: string) {
  return projectPostgres(readSample(input));
}

export function projectPostgres(input: Record<string, unknown>) {
  const data = { ...input };
  const time = String(data['app.timestamp']);
  const sql =
    data['app.error_severity'] === 'ERROR'
      ? data['app.statement']
      : data['app.error_severity'] === 'LOG' &&
          (data['app.state_code'] === undefined ||
            data['app.state_code'] === '00000')
        ? /^duration:\s+[0-9.]+ ms\s+(?:statement|execute [^:\n]+):\s+([\s\S]+)$/.exec(
            String(data['app.message'])
          )?.[1]
        : undefined;
  if (
    typeof sql !== 'string' ||
    !sql.trim() ||
    !/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)? UTC$/.test(time)
  )
    return null;
  data['app.datetime'] = new Date(
    time.replace(' UTC', 'Z').replace(' ', 'T')
  ).toISOString();
  data['app.query_string'] = sql;
  data['app.event_action'] =
    data['app.ps'] && data['app.ps'] !== 'idle'
      ? data['app.ps']
      : /^\s*([a-zA-Z]+)\b/.exec(sql)?.[1]?.toUpperCase();
  data['app.status'] =
    data['app.error_severity'] === 'ERROR' ? 'error' : 'success';
  return data;
}

export function validateFilter(filter?: LogFilter) {
  if (!filter) return '';
  for (const [index, condition] of filter.Conditions.entries()) {
    const keys = condition.Source.split('.');
    if (
      keys[0] !== 'app' ||
      keys.length < 2 ||
      keys.length > 6 ||
      !keys.every(validKey) ||
      /password|passwd|token|secret|authorization|api[_-]?key|cookie|private[_-]?key/i.test(
        condition.Source
      )
    ) {
      return `Condition ${index + 1} needs a non-sensitive app.* field.`;
    }
    if (
      !condition.Value ||
      new TextEncoder().encode(condition.Value).length > 256 ||
      /[\r\n]/.test(condition.Value)
    ) {
      return `Enter a value up to 256 bytes for condition ${index + 1}.`;
    }
  }
  return '';
}

export const sensitivePath =
  /password|passwd|token|secret|authorization|api[_-]?key|cookie|private[_-]?key/i;

export function redactValue(value: string) {
  return value.replace(
    /\b(password|passwd|[\w-]*token|secret|authorization|api[_-]?key|cookie|private[_-]?key)["']?\s*[:=]\s*.*/gi,
    '$1=[REDACTED]'
  );
}

// Never evaluate user-supplied regular expressions on the browser thread.
export function sampleDecision(
  filter: LogFilter,
  data: Record<string, unknown>
) {
  const results = filter.Conditions.map(({ Source, Operator, Value }) => {
    const raw = data[Source];
    const input = typeof raw === 'string' ? redactValue(raw) : raw;
    if (input === undefined || input === null) return false;
    if (Operator === 'regex') return undefined;
    return Operator === 'equals'
      ? String(input) === Value
      : String(input).includes(Value);
  });
  const any = filter.Mode === 'OR';
  if (results.includes(any)) return any;
  return results.includes(undefined) ? undefined : !any;
}
function convert(value: unknown, type: string, codec?: string) {
  if (value === undefined || value === null) return null;
  const s = String(value);
  if (type === 'string') {
    // Redaction can consume the closing quote of a sensitive assignment.
    if (
      codec === 'LOG' &&
      s.length >= 2 &&
      s.startsWith('"') &&
      s.endsWith('"')
    )
      return redactValue(s.slice(1, -1));
    return redactValue(s);
  }
  if (type === 'boolean')
    return ['true', 'false'].includes(s) ? s === 'true' : null;
  if (type === 'timestamp')
    return /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(
      s
    ) && Number.isFinite(Date.parse(s))
      ? new Date(s).toISOString()
      : null;
  if (!/^-?(0|[1-9]\d*)(\.\d+)?([eE][+-]?\d+)?$/.test(s)) return null;
  const n = Number(s);
  return (type === 'integer' ? Number.isSafeInteger(n) : Number.isFinite(n))
    ? n
    : null;
}
function cell(value: unknown, sep: string, managed: boolean) {
  let s = String(value ?? '');
  if (typeof value === 'string' && /^(?:[\r\t\n]|\s*[=+\-@])/.test(s))
    s = `'${s}`;
  return managed || s.includes(sep) || /["\r\n]/.test(s)
    ? `"${s.replace(/"/g, '""')}"`
    : s;
}
export function validate(format: Format) {
  if (format.Codec === 'LOG') {
    const enabled = format.Fields.filter((f) => f.Enabled);
    if (enabled.length !== 1 || enabled[0].Type !== 'string')
      return 'Raw text requires exactly one enabled string field.';
  }
  const used = new Set<string>();
  for (const [i, f] of format.Fields.entries()) {
    const keys = f.Source.split('.');
    if (
      !Object.prototype.hasOwnProperty.call(metadata, f.Source) &&
      !(
        keys[0] === 'app' &&
        keys.length >= 2 &&
        keys.length <= 6 &&
        keys.every(validKey)
      )
    )
      return `Row ${i + 1} needs a metadata key or an app.* path.`;
    if (!validKey(f.Name)) return `Row ${i + 1} needs a valid output name.`;
    if (f.Default !== '' && convert(f.Default, f.Type) === null)
      return `Row ${i + 1} needs a ${f.Type} default.`;
    if (f.Enabled) {
      if (used.has(f.Name)) return `Duplicate output name “${f.Name}”.`;
      used.add(f.Name);
    }
  }
  return used.size ? '' : 'Enable at least one field.';
}

export function preview(
  format: Format,
  data: Record<string, unknown>,
  pretty: boolean,
  managed = false
) {
  const fields = format.Fields.filter((f) => f.Enabled);
  const names = fields.map((f) => f.Name);
  let missing = 0;
  const values = fields.map((f) => {
    if (sensitivePath.test(f.Source))
      return f.Type === 'string' ? '[REDACTED]' : null;
    const value = convert(data[f.Source], f.Type, format.Codec);
    if (value !== null) return value;
    missing += 1;
    return f.Default === '' ? null : convert(f.Default, f.Type, format.Codec);
  });
  const sep = format.Codec === 'TSV' ? '\t' : format.Separator;
  const output =
    format.Codec === 'JSONL'
      ? JSON.stringify(
          Object.fromEntries(names.map((n, i) => [n, values[i]])),
          null,
          pretty ? 2 : 0
        )
      : format.Codec === 'LOG'
        ? String(values[0] ?? '')
            .replace(/\r/g, '\\r')
            .replace(/\n/g, '\\n')
        : values.map((v) => cell(v, sep, managed)).join(sep);
  return { output, missing, names, values };
}
