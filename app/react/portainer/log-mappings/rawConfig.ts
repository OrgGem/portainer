import YAML from 'yaml';

import {
  Field,
  FilterCondition,
  Format,
  LogFilter,
  field,
  validate,
  validateFilter,
} from './format';

export type RawSyntax = 'json' | 'yaml';

export type RawParseResult =
  | { ok: true; format: Format; filter?: LogFilter }
  | { ok: false; error: string };

const CODECS = ['JSONL', 'CSV', 'TSV', 'LOG'] as const;
const SEPARATORS = [',', ';', '|'] as const;
const FIELD_TYPES = [
  'string',
  'integer',
  'number',
  'boolean',
  'timestamp',
] as const;
const FILTER_MODES = ['AND', 'OR'] as const;
const FILTER_OPERATORS = ['equals', 'contains', 'regex'] as const;
const MAX_RAW_LENGTH = 65536;

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return (
    value !== null &&
    typeof value === 'object' &&
    !Array.isArray(value) &&
    Object.getPrototypeOf(value) === Object.prototype
  );
}

function normalizeObject(
  value: unknown,
  allowed: Record<string, string>,
  context: string
): { ok: true; data: Record<string, unknown> } | { ok: false; error: string } {
  if (!isPlainObject(value)) {
    return { ok: false, error: `${context} must be an object.` };
  }
  const data: Record<string, unknown> = {};
  for (const [rawKey, val] of Object.entries(value)) {
    if (
      rawKey === '__proto__' ||
      rawKey === 'constructor' ||
      rawKey === 'prototype'
    ) {
      return { ok: false, error: `${context} contains a disallowed key.` };
    }
    const canonical = allowed[rawKey.toLowerCase()];
    if (!canonical) {
      return {
        ok: false,
        error: `${context} has unknown property "${rawKey}".`,
      };
    }
    if (Object.prototype.hasOwnProperty.call(data, canonical)) {
      return {
        ok: false,
        error: `${context} has duplicate property "${canonical}".`,
      };
    }
    data[canonical] = val;
  }
  return { ok: true, data };
}

export function serializeRawMapping(
  format: Format,
  filter: LogFilter | undefined,
  syntax: RawSyntax
): string {
  const doc: Record<string, unknown> = {
    Codec: format.Codec,
    ...(format.Codec === 'CSV' ? { Separator: format.Separator } : {}),
    Fields: format.Fields.map((f) => ({
      Source: f.Source,
      Name: f.Name,
      Type: f.Type,
      Enabled: f.Enabled,
      ...(f.Default !== '' ? { Default: f.Default } : {}),
    })),
  };
  if (filter && filter.Conditions.length > 0) {
    doc.Filter = {
      Mode: filter.Mode,
      Conditions: filter.Conditions.map((c) => ({
        Source: c.Source,
        Operator: c.Operator,
        Value: c.Value,
      })),
    };
  }
  if (syntax === 'yaml') {
    return YAML.stringify(doc, { indent: 2 }).trimEnd();
  }
  return JSON.stringify(doc, null, 2);
}

function parseFields(
  rawFields: unknown
): { ok: true; fields: Field[] } | { ok: false; error: string } {
  if (!Array.isArray(rawFields) || rawFields.length === 0) {
    return { ok: false, error: 'Fields must be a non-empty list.' };
  }
  if (rawFields.length > 64) {
    return { ok: false, error: 'Fields supports at most 64 rows.' };
  }
  const fields: Field[] = [];
  for (const [index, entry] of rawFields.entries()) {
    const rowLabel = `Field ${index + 1}`;
    const normalized = normalizeObject(
      entry,
      {
        source: 'Source',
        name: 'Name',
        type: 'Type',
        enabled: 'Enabled',
        default: 'Default',
      },
      rowLabel
    );
    if (!normalized.ok) return normalized;
    const item = normalized.data;
    if (typeof item.Source !== 'string' || !item.Source.trim()) {
      return { ok: false, error: `${rowLabel} requires a Source string.` };
    }
    const source = item.Source.trim();
    if (source.length > 330) {
      return { ok: false, error: `${rowLabel} Source exceeds 330 characters.` };
    }
    const fallback = field(source);

    let name = fallback.Name;
    if (item.Name !== undefined) {
      if (typeof item.Name !== 'string') {
        return { ok: false, error: `${rowLabel} Name must be a string.` };
      }
      if (item.Name.length > 64) {
        return { ok: false, error: `${rowLabel} Name exceeds 64 characters.` };
      }
      name = item.Name;
    }

    let type = fallback.Type;
    if (item.Type !== undefined) {
      if (
        typeof item.Type !== 'string' ||
        !(FIELD_TYPES as readonly string[]).includes(item.Type)
      ) {
        return {
          ok: false,
          error: `${rowLabel} Type must be one of: ${FIELD_TYPES.join(', ')}.`,
        };
      }
      type = item.Type;
    }

    let enabled = true;
    if (item.Enabled !== undefined) {
      if (typeof item.Enabled !== 'boolean') {
        return { ok: false, error: `${rowLabel} Enabled must be a boolean.` };
      }
      enabled = item.Enabled;
    }

    let defaultVal = '';
    if (item.Default !== undefined && item.Default !== null) {
      if (
        typeof item.Default !== 'string' &&
        typeof item.Default !== 'number' &&
        typeof item.Default !== 'boolean'
      ) {
        return {
          ok: false,
          error: `${rowLabel} Default must be a string, number, or boolean.`,
        };
      }
      defaultVal = String(item.Default);
      if (new TextEncoder().encode(defaultVal).byteLength > 256) {
        return {
          ok: false,
          error: `${rowLabel} Default exceeds 256 bytes.`,
        };
      }
    }

    fields.push({
      Source: source,
      Name: name,
      Type: type,
      Enabled: enabled,
      Default: defaultVal,
    });
  }
  return { ok: true, fields };
}

function parseFilter(
  rawFilter: unknown
): { ok: true; filter?: LogFilter } | { ok: false; error: string } {
  if (rawFilter === undefined || rawFilter === null) {
    return { ok: true, filter: undefined };
  }
  const normalized = normalizeObject(
    rawFilter,
    { mode: 'Mode', conditions: 'Conditions' },
    'Filter'
  );
  if (!normalized.ok) return normalized;
  const f = normalized.data;

  let mode: LogFilter['Mode'] = 'AND';
  if (f.Mode !== undefined) {
    if (
      typeof f.Mode !== 'string' ||
      !(FILTER_MODES as readonly string[]).includes(f.Mode)
    ) {
      return { ok: false, error: 'Filter Mode must be AND or OR.' };
    }
    mode = f.Mode as LogFilter['Mode'];
  }

  if (!Array.isArray(f.Conditions)) {
    return { ok: false, error: 'Filter Conditions must be a list.' };
  }
  if (f.Conditions.length === 0) {
    return { ok: true, filter: undefined };
  }
  if (f.Conditions.length > 8) {
    return { ok: false, error: 'Filter supports at most 8 conditions.' };
  }

  const conditions: FilterCondition[] = [];
  for (const [index, entry] of f.Conditions.entries()) {
    const condLabel = `Filter condition ${index + 1}`;
    const cNorm = normalizeObject(
      entry,
      { source: 'Source', operator: 'Operator', value: 'Value' },
      condLabel
    );
    if (!cNorm.ok) return cNorm;
    const c = cNorm.data;
    if (typeof c.Source !== 'string' || !c.Source.trim()) {
      return { ok: false, error: `${condLabel} requires a Source string.` };
    }
    if (
      typeof c.Operator !== 'string' ||
      !(FILTER_OPERATORS as readonly string[]).includes(c.Operator)
    ) {
      return {
        ok: false,
        error: `${condLabel} Operator must be one of: ${FILTER_OPERATORS.join(', ')}.`,
      };
    }
    if (typeof c.Value !== 'string') {
      return { ok: false, error: `${condLabel} Value must be a string.` };
    }
    conditions.push({
      Source: c.Source.trim(),
      Operator: c.Operator as FilterCondition['Operator'],
      Value: c.Value,
    });
  }

  const parsed: LogFilter = { Mode: mode, Conditions: conditions };
  const filterErr = validateFilter(parsed);
  if (filterErr) {
    return { ok: false, error: filterErr };
  }
  return { ok: true, filter: parsed };
}

export function parseRawMapping(
  text: string,
  syntax: RawSyntax
): RawParseResult {
  const trimmed = text.trim();
  if (!trimmed) {
    return { ok: false, error: 'Raw config cannot be empty.' };
  }
  if (text.length > MAX_RAW_LENGTH) {
    return {
      ok: false,
      error: `Raw config exceeds the ${MAX_RAW_LENGTH} character limit.`,
    };
  }

  let parsedDoc: unknown;
  try {
    parsedDoc =
      syntax === 'json'
        ? JSON.parse(trimmed)
        : YAML.parse(trimmed, {
            schema: 'core',
            maxAliasCount: 0,
            prettyErrors: true,
          });
  } catch (err) {
    const message = err instanceof Error ? err.message : 'Invalid syntax.';
    return {
      ok: false,
      error: `Invalid ${syntax.toUpperCase()}: ${message.split('\n')[0]}`,
    };
  }

  const root = normalizeObject(
    parsedDoc,
    {
      codec: 'Codec',
      separator: 'Separator',
      fields: 'Fields',
      filter: 'Filter',
    },
    'Config'
  );
  if (!root.ok) return root;
  const doc = root.data;

  if (
    typeof doc.Codec !== 'string' ||
    !(CODECS as readonly string[]).includes(doc.Codec)
  ) {
    return {
      ok: false,
      error: `Codec must be one of: ${CODECS.join(', ')}.`,
    };
  }

  let separator = ',';
  if (doc.Separator !== undefined) {
    if (
      typeof doc.Separator !== 'string' ||
      !(SEPARATORS as readonly string[]).includes(doc.Separator)
    ) {
      return {
        ok: false,
        error: `Separator must be one of: ${SEPARATORS.join(' ')}.`,
      };
    }
    if (doc.Codec === 'CSV') {
      separator = doc.Separator;
    }
  }

  const parsedFields = parseFields(doc.Fields);
  if (!parsedFields.ok) return parsedFields;

  const format: Format = {
    Codec: doc.Codec,
    Separator: separator,
    Fields: parsedFields.fields,
  };
  const formatErr = validate(format);
  if (formatErr) {
    return { ok: false, error: formatErr };
  }

  const parsedFilter = parseFilter(doc.Filter);
  if (!parsedFilter.ok) return parsedFilter;

  return {
    ok: true,
    format,
    filter: parsedFilter.filter,
  };
}
