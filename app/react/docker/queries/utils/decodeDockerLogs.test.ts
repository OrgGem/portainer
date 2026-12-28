import { decodeDockerLogs } from './decodeDockerLogs';

const encoder = new TextEncoder();

function frame(stream: number, payload: string | Uint8Array) {
  const data = typeof payload === 'string' ? encoder.encode(payload) : payload;
  const result = new Uint8Array(8 + data.length);
  result[0] = stream;
  new DataView(result.buffer).setUint32(4, data.length);
  result.set(data, 8);
  return result;
}

function body(...parts: Uint8Array[]) {
  return new Uint8Array(parts.flatMap((part) => Array.from(part))).buffer;
}

const stamp = '2026-12-27T10:00:00.000000001Z ';

describe('decodeDockerLogs', () => {
  it('splits frames by their size', () => {
    // A payload of 10 bytes puts a newline byte in the frame header.
    const data = body(
      frame(1, '123456789\n'),
      frame(1, 'ABCDEFGHI\n'),
      frame(2, 'to stderr\n'),
      frame(1, `${'y'.repeat(265)}\n`)
    );

    expect(decodeDockerLogs(data)).toBe(
      `123456789\nABCDEFGHI\nto stderr\n${'y'.repeat(265)}\n`
    );
  });

  it('joins a line split over frames, without the repeated timestamps', () => {
    const [first, second] = [
      encoder.encode('é').slice(0, 1),
      encoder.encode('é').slice(1),
    ];
    const data = body(
      frame(1, new Uint8Array([...encoder.encode(`${stamp}a`), ...first])),
      frame(2, `${stamp}between\n`),
      frame(1, new Uint8Array([...encoder.encode(stamp), ...second, 10]))
    );

    expect(decodeDockerLogs(data, true)).toBe(`${stamp}between\n${stamp}aé\n`);
  });

  it('keeps an unfinished last line', () => {
    expect(decodeDockerLogs(body(frame(1, 'no newline')))).toBe('no newline\n');
  });

  it('returns the text of a TTY log unchanged', () => {
    const text = '{"level":"info"}\r\n12345678 more\r\n';

    expect(decodeDockerLogs(encoder.encode(text).buffer)).toBe(text);
    expect(decodeDockerLogs(new ArrayBuffer(0))).toBe('');
  });
});
