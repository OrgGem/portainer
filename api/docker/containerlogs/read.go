// Package containerlogs reads and filters the Docker log stream of one container.
package containerlogs

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	// maxLineBytes is the longest line returned. The rest of a longer line is dropped.
	maxLineBytes = 64 << 10
	// dockerChunk is the size at which Docker splits one long line into several
	// messages. With timestamps enabled, every message carries its own timestamp.
	dockerChunk = 16 << 10
	// stampRoom covers the RFC 3339 timestamp and the space Docker puts before a message.
	stampRoom = 64

	StreamStdout = "stdout"
	StreamStderr = "stderr"
	StreamTTY    = "tty"
)

// Line is one log line of a container.
type Line struct {
	// Docker timestamp in RFC 3339 format with nanoseconds, empty when Docker sent none
	Time string `json:"time" validate:"required"`
	// stdout, stderr or tty
	Stream string `json:"stream" validate:"required"`
	// Raw text of the line, including any ANSI color codes
	Text string `json:"text" validate:"required"`
	// The line matches the keyword
	Match bool `json:"match,omitempty"`
	// Lines were skipped between the previous returned line and this one
	Gap bool `json:"gap,omitempty"`
	// The line was longer than 64 KiB and has been cut
	Truncated bool `json:"truncated,omitempty"`

	at time.Time
}

// Read decodes a log stream that Docker returned with timestamps enabled and passes
// every line to emit. Returning false from emit stops reading.
func Read(r io.Reader, tty bool, emit func(Line) bool) error {
	br := bufio.NewReaderSize(r, 64<<10)
	if tty {
		return readTTY(br, emit)
	}

	return readMultiplexed(br, emit)
}

type partial struct {
	line   Line
	text   []byte
	active bool
}

func (p *partial) start(stream string, data []byte) {
	stamp, text, at := splitTimestamp(data)
	p.line = Line{Time: stamp, Stream: stream, at: at}
	p.text = p.text[:0]
	p.active = true
	p.add(text)
}

func (p *partial) add(data []byte) {
	room := maxLineBytes - len(p.text)
	complete := len(data) > 0 && data[len(data)-1] == '\n'
	if complete {
		data = data[:len(data)-1]
	}
	if len(data) > room {
		data = data[:room]
		p.line.Truncated = true
	}
	p.text = append(p.text, data...)
}

func (p *partial) finish() Line {
	p.active = false
	p.line.Text = string(bytes.TrimSuffix(p.text, []byte("\r")))

	return p.line
}

// splitTimestamp separates the leading Docker timestamp from the message.
// A message without one is returned unchanged.
func splitTimestamp(data []byte) (string, []byte, time.Time) {
	stamp, _, found := bytes.Cut(data[:min(len(data), stampRoom)], []byte(" "))
	if !found {
		return "", data, time.Time{}
	}

	at, err := time.Parse(time.RFC3339Nano, string(stamp))
	if err != nil {
		return "", data, time.Time{}
	}

	return string(stamp), data[len(stamp)+1:], at
}

// Without a TTY, Docker sends one frame per message: an 8 byte header holding
// the stream and the payload size, followed by the payload.
func readMultiplexed(br *bufio.Reader, emit func(Line) bool) error {
	var header [8]byte
	var streams [2]partial
	payload := make([]byte, maxLineBytes+stampRoom)

	for {
		if _, err := io.ReadFull(br, header[:]); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}

		size := int64(binary.BigEndian.Uint32(header[4:]))
		kept := int(min(size, int64(len(payload))))
		if _, err := io.ReadFull(br, payload[:kept]); err != nil {
			return err
		}
		if _, err := io.CopyN(io.Discard, br, size-int64(kept)); err != nil {
			return err
		}

		var p *partial
		var name string
		switch header[0] {
		case 1:
			p, name = &streams[0], StreamStdout
		case 2:
			p, name = &streams[1], StreamStderr
		case 3:
			return fmt.Errorf("docker log error: %s", bytes.TrimSpace(payload[:min(kept, 1024)]))
		default:
			return errors.New("invalid docker log frame")
		}

		data := payload[:kept]
		if p.active {
			_, data, _ = splitTimestamp(data)
			p.add(data)
		} else {
			p.start(name, data)
		}

		if len(data) > 0 && data[len(data)-1] == '\n' {
			if !emit(p.finish()) {
				return nil
			}
		}
	}

	for i := range streams {
		if streams[i].active && !emit(streams[i].finish()) {
			return nil
		}
	}

	return nil
}

// With a TTY there are no frames: the stream is plain text, one line per message
// except for long lines, which repeat the timestamp every 16 KiB.
func readTTY(br *bufio.Reader, emit func(Line) bool) error {
	var raw []byte

	for {
		raw = raw[:0]
		var readErr error
		dropped := false
		for {
			chunk, err := br.ReadSlice('\n')
			// Keep enough to hold a full line and its repeated timestamps.
			if room := maxLineBytes + 8*stampRoom - len(raw); len(chunk) > room {
				chunk, dropped = chunk[:room], true
			}
			raw = append(raw, chunk...)
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			readErr = err

			break
		}

		if len(raw) > 0 {
			stamp, text, at := splitTimestamp(bytes.TrimSuffix(raw, []byte("\n")))
			for offset := dockerChunk; stamp != "" && offset < len(text); offset += dockerChunk {
				if repeated, rest, _ := splitTimestamp(text[offset:]); repeated != "" {
					text = append(text[:offset], rest...)
				}
			}

			line := Line{Time: stamp, Stream: StreamTTY, Truncated: dropped, at: at}
			if len(text) > maxLineBytes {
				text, line.Truncated = text[:maxLineBytes], true
			}
			line.Text = string(bytes.TrimSuffix(text, []byte("\r")))

			if !emit(line) {
				return nil
			}
		}

		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
