const HEADER_LENGTH = 8;
const NEWLINE = 10;
const SPACE = 32;
const TIMESTAMP =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;

/**
 * Turns the body of a Docker log response into text.
 *
 * Without a TTY the body is a series of frames: 8 bytes holding the stream and
 * the payload size, then the payload. With a TTY it is plain text.
 */
export function decodeDockerLogs(body: ArrayBuffer, timestamps = false) {
  const bytes = new Uint8Array(body);
  const decoder = new TextDecoder();

  if (!isFramed(bytes)) {
    return decoder.decode(bytes);
  }

  const view = new DataView(body);
  const lines: string[] = [];
  // Lines longer than 16 KiB arrive in several frames of the same stream.
  const unfinished = new Map<number, Uint8Array[]>();

  for (let offset = 0; offset + HEADER_LENGTH <= bytes.length; ) {
    const stream = bytes[offset];
    const end = offset + HEADER_LENGTH + view.getUint32(offset + 4);
    let payload: Uint8Array = bytes.subarray(offset + HEADER_LENGTH, end);
    offset = end;

    const parts = unfinished.get(stream);
    // Docker repeats the timestamp on every part of a long line.
    if (parts && timestamps) {
      payload = removeTimestamp(payload);
    }

    const complete = payload[payload.length - 1] === NEWLINE;
    if (!parts && complete) {
      lines.push(decoder.decode(payload));
    } else if (complete) {
      lines.push(decoder.decode(join([...parts!, payload])));
      unfinished.delete(stream);
    } else if (parts) {
      parts.push(payload);
    } else {
      unfinished.set(stream, [payload]);
    }
  }

  unfinished.forEach((parts) => lines.push(`${decoder.decode(join(parts))}\n`));

  return lines.join('');
}

// Text cannot start with a stream number followed by three zero bytes.
function isFramed(bytes: Uint8Array) {
  return (
    bytes.length >= HEADER_LENGTH &&
    bytes[0] <= 3 &&
    bytes[1] === 0 &&
    bytes[2] === 0 &&
    bytes[3] === 0
  );
}

function removeTimestamp(payload: Uint8Array) {
  const space = payload.subarray(0, 64).indexOf(SPACE);
  const stamp = new TextDecoder().decode(payload.subarray(0, space));

  return space > 0 && TIMESTAMP.test(stamp)
    ? payload.subarray(space + 1)
    : payload;
}

function join(parts: Uint8Array[]) {
  const result = new Uint8Array(
    parts.reduce((length, part) => length + part.length, 0)
  );
  parts.reduce((offset, part) => {
    result.set(part, offset);
    return offset + part.length;
  }, 0);

  return result;
}
