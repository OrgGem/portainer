import { Format, LogFilter, presets } from './format';
import { parseRawMapping, serializeRawMapping } from './rawConfig';

describe('rawConfig serialization and parsing', () => {
  const sampleFormat: Format = {
    Codec: 'CSV',
    Separator: ';',
    Fields: [
      {
        Source: 'timestamp',
        Name: 'timestamp',
        Type: 'timestamp',
        Enabled: true,
        Default: '',
      },
      {
        Source: 'app.http.status',
        Name: 'status',
        Type: 'integer',
        Enabled: true,
        Default: '0',
      },
      {
        Source: 'app.http.path',
        Name: 'path',
        Type: 'string',
        Enabled: false,
        Default: '',
      },
    ],
  };

  const sampleFilter: LogFilter = {
    Mode: 'OR',
    Conditions: [
      { Source: 'app.level', Operator: 'equals', Value: 'error' },
      { Source: 'app.http.path', Operator: 'contains', Value: '/orders' },
    ],
  };

  test('round-trips Format and Filter losslessly in JSON and YAML', () => {
    for (const syntax of ['json', 'yaml'] as const) {
      const serialized = serializeRawMapping(
        sampleFormat,
        sampleFilter,
        syntax
      );
      const parsed = parseRawMapping(serialized, syntax);
      expect(parsed).toEqual({
        ok: true,
        format: sampleFormat,
        filter: sampleFilter,
      });
    }
  });

  test('requires a single enabled string for raw output, including in YAML', () => {
    const fields = [{ Source: 'app.status', Type: 'integer', Enabled: false }];
    const valid = parseRawMapping(
      JSON.stringify({
        Codec: 'LOG',
        Fields: [...fields, { Source: 'message' }],
      }),
      'json'
    );
    if (!valid.ok) throw new Error(valid.error);
    const yaml = serializeRawMapping(valid.format, undefined, 'yaml');
    expect(parseRawMapping(yaml, 'yaml')).toEqual(valid);
    for (const Fields of [
      fields,
      [{ Source: 'app.status', Type: 'integer' }],
      [{ Source: 'message' }, { Source: 'app.detail' }],
    ]) {
      expect(
        parseRawMapping(JSON.stringify({ Codec: 'LOG', Fields }), 'yaml')
      ).toMatchObject({
        ok: false,
        error: expect.stringContaining('exactly one enabled string field'),
      });
    }
  });

  test('applies sensible defaults for omitted Name, Type, Enabled, Default, and Filter Mode', () => {
    const yaml = [
      'codec: JSONL',
      'fields:',
      '  - source: timestamp',
      '  - source: app.http.status',
      '    type: integer',
      '    default: 200',
      'filter:',
      '  conditions:',
      '    - source: app.level',
      '      operator: equals',
      '      value: warn',
    ].join('\n');

    const parsed = parseRawMapping(yaml, 'yaml');
    expect(parsed).toEqual({
      ok: true,
      format: {
        Codec: 'JSONL',
        Separator: ',',
        Fields: [
          {
            Source: 'timestamp',
            Name: 'timestamp',
            Type: 'timestamp',
            Enabled: true,
            Default: '',
          },
          {
            Source: 'app.http.status',
            Name: 'status',
            Type: 'integer',
            Enabled: true,
            Default: '200',
          },
        ],
      },
      filter: {
        Mode: 'AND',
        Conditions: [
          { Source: 'app.level', Operator: 'equals', Value: 'warn' },
        ],
      },
    });
  });

  test('rejects unknown properties, invalid types, sensitive filters, and YAML aliases', () => {
    expect(
      parseRawMapping('{"Codec":"JSONL","Unknown":1,"Fields":[]}', 'json')
    ).toEqual({
      ok: false,
      error: 'Config has unknown property "Unknown".',
    });

    expect(
      parseRawMapping(
        '{"Codec":"JSONL","Fields":[{"Source":"timestamp","Type":"int"}]}',
        'json'
      )
    ).toEqual({
      ok: false,
      error:
        'Field 1 Type must be one of: string, integer, number, boolean, timestamp.',
    });

    const sensitiveFilter = parseRawMapping(
      JSON.stringify({
        Codec: 'JSONL',
        Fields: presets[0].Format.Fields,
        Filter: {
          Mode: 'AND',
          Conditions: [
            { Source: 'app.password', Operator: 'equals', Value: 'secret' },
          ],
        },
      }),
      'json'
    );
    expect(sensitiveFilter).toEqual({
      ok: false,
      error: expect.stringContaining('non-sensitive'),
    });

    const aliasBomb = parseRawMapping(
      [
        'Codec: JSONL',
        'Fields:',
        '  - &f',
        '    Source: timestamp',
        '    Name: ts1',
        '  - *f',
      ].join('\n'),
      'yaml'
    );
    expect(aliasBomb.ok).toBe(false);
  });

  test('treats empty Filter.Conditions as undefined filter', () => {
    const parsed = parseRawMapping(
      JSON.stringify({
        Codec: 'JSONL',
        Fields: [{ Source: 'timestamp', Name: 'timestamp', Type: 'timestamp' }],
        Filter: { Mode: 'AND', Conditions: [] },
      }),
      'json'
    );
    expect(parsed).toEqual({
      ok: true,
      format: {
        Codec: 'JSONL',
        Separator: ',',
        Fields: [
          {
            Source: 'timestamp',
            Name: 'timestamp',
            Type: 'timestamp',
            Enabled: true,
            Default: '',
          },
        ],
      },
      filter: undefined,
    });
  });
});
