package logexport

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"time"
)

const lineLimit = 256 << 10

// Docker's non-TTY stream multiplexes stdout and stderr in 8-byte frames.
// With a TTY, Docker combines both streams and omits the frame headers.
func ReadLogs(r io.Reader, tty bool, metadata Event, emit func(Event) error) error {
	line := func(stream string, data []byte) error {
		stamp, msg, ok := bytes.Cut(data, []byte(" "))
		t, err := time.Parse(time.RFC3339Nano, string(stamp))
		if !ok || err != nil {
			return errors.New("missing Docker timestamp")
		}
		metadata.Stream = stream
		metadata.Time = t
		metadata.Message = string(bytes.TrimSuffix(msg, []byte("\r")))
		return emit(metadata)
	}
	if tty {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(nil, lineLimit)
		for scanner.Scan() {
			if err := line("tty", scanner.Bytes()); err != nil {
				return err
			}
		}
		return scanner.Err()
	}
	var header [8]byte
	var pending [3][]byte
	for {
		_, err := io.ReadFull(r, header[:])
		if errors.Is(err, io.EOF) {
			for i, s := range pending {
				if len(s) > 0 {
					if err := line(streamName(i), s); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
		id := int(header[0])
		if id != 1 && id != 2 {
			return errors.New("invalid Docker log frame")
		}
		n := binary.BigEndian.Uint32(header[4:])
		if n > lineLimit {
			return ErrLimit
		}
		part := make([]byte, n)
		if _, err = io.ReadFull(r, part); err != nil {
			return err
		}
		pending[id] = append(pending[id], part...)
		for {
			data, rest, found := bytes.Cut(pending[id], []byte("\n"))
			if len(data) > lineLimit {
				return ErrLimit
			}
			if !found {
				break
			}
			if err = line(streamName(id), data); err != nil {
				return err
			}
			pending[id] = rest
		}
	}
}
func streamName(id int) string {
	if id == 2 {
		return "stderr"
	}
	return "stdout"
}
