import { formatLogs } from './formatLogs';

const E = '\u001b';

function spans(logs: string) {
  return formatLogs(logs).map((line) =>
    line.spans
      .filter((span) => span.text)
      .map((span) => `${span.fgColor ?? '-'} ${span.text}`)
  );
}

describe('formatLogs', () => {
  it('keeps a color until it is reset, across lines', () => {
    expect(spans(`${E}[31mone\ntwo${E}[0m\nthree`)).toStrictEqual([
      ['rgb(128, 0, 0) one'],
      ['rgb(128, 0, 0) two'],
      ['- three'],
    ]);
  });

  it('keeps the colors of the lines before a cursor code', () => {
    expect(spans(`${E}[31merror${E}[0m\nprogress${E}[2K done`)).toStrictEqual([
      ['rgb(128, 0, 0) error'],
      ['- progress', '-  done'],
    ]);
  });

  it('keeps every line of a long colored log', () => {
    const logs = Array.from(
      { length: 20000 },
      (_, i) => `${E}[32mINFO${E}[0m request ${i}`
    ).join('\n');

    const lines = formatLogs(logs);

    expect(lines).toHaveLength(20000);
    expect(lines[19999].line).toBe('INFO request 19999');
  });

  it('formats JSON lines and skips empty ones', () => {
    expect(
      formatLogs('\n{"level":"info","message":"ready"}\n\n').map((l) => l.line)
    ).toStrictEqual(['INF ready ']);
  });

  it.each([
    ['numeric level', '{"level":30,"msg":"ready"}', '30'],
    ['object level', '{"level":{"n":1},"message":"ready"}', '{"n":1}'],
    ['object time', '{"time":{"s":1},"message":"ready"}', '{"s":1}'],
    ['plain stack trace', '{"stack_trace":["at main"],"message":"ready"}', ''],
  ])('writes a JSON %s as text', (_, raw, expected) => {
    const lines = formatLogs(raw);
    const texts = lines.flatMap((line) => line.spans.map((span) => span.text));

    texts.forEach((text) => expect(typeof text).toBe('string'));
    expect(lines[0].line).toContain(expected);
  });

  it.each([
    ['JSON', '{"level":"info","message":"done","a":1,"b":"two","c":3}'],
    ['zerolog', '2022/02/01 04:30AM INF x/y/z.go:12 > done | a=1 b=two c=3'],
  ])('writes each field of a %s line once', (_, raw) => {
    const [{ line, spans }] = formatLogs(raw);

    expect(line).toContain('done | a=1 b=two c=3');
    expect(line).toBe(spans.map((span) => span.text).join(''));
  });
});
