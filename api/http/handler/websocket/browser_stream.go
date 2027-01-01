package websocket

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"time"

	"github.com/docker/docker/pkg/stdcopy"
	"github.com/gorilla/websocket"
)

type browserOutput struct{ *websocket.Conn }

func (w browserOutput) Write(p []byte) (int, error) {
	if err := w.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return 0, err
	}
	if err := w.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// One reader and one writer, with backpressure in both directions. Docker
// prefixes non-TTY stdout with multiplex headers; passing them to RFB would
// corrupt the first frame. Never relay worker stderr to the browser.
func proxyBrowser(ctx context.Context, conn *websocket.Conn, stream io.ReadWriteCloser, alive func(context.Context) error) error {
	defer stream.Close()
	done := make(chan error, 2)
	conn.SetReadLimit(64 << 10)
	refresh := func(string) error { return conn.SetReadDeadline(time.Now().Add(65 * time.Second)) }
	conn.SetPongHandler(refresh)
	if err := refresh(""); err != nil {
		return errors.New("Browser disconnected.")
	}
	go func() {
		for {
			typ, reader, err := conn.NextReader()
			if err != nil {
				done <- nil
				return
			}
			if typ != websocket.BinaryMessage {
				done <- errors.New("Binary browser data required.")
				return
			}
			if _, err := io.Copy(stream, reader); err != nil {
				done <- errors.New("Browser input disconnected.")
				return
			}
		}
	}()
	go func() {
		_ = copyBrowserOutput(browserOutput{conn}, stream)
		done <- errors.New("Browser stream closed. Check the browser runtime and its memory limit.")
	}()
	checks := time.NewTicker(10 * time.Second)
	defer checks.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-done:
			return err
		case <-checks.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(3*time.Second)); err != nil {
				return nil
			}
			check, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := alive(check)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}

// Stream Docker frames in bounded chunks. Never allocate based on a remote
// length field, even if the Agent terminates a frame prematurely.
func copyBrowserOutput(dst io.Writer, src io.Reader) error {
	var header [8]byte
	buf := make([]byte, 32<<10)
	for {
		if _, err := io.ReadFull(src, header[:]); err != nil {
			return err
		}
		size := int64(binary.BigEndian.Uint32(header[4:]))
		if size > 4<<20 {
			return errors.New("oversized Docker output frame")
		}
		out := dst
		switch stdcopy.StdType(header[0]) {
		case stdcopy.Stdout:
		case stdcopy.Stderr:
			out = io.Discard
		default:
			return errors.New("invalid Docker output frame")
		}
		if n, err := io.CopyBuffer(out, io.LimitReader(src, size), buf); err != nil || n != size {
			return io.ErrUnexpectedEOF
		}
	}
}

const (
	// Version (12), security type (1) and ClientInit (1) from an RFB 3.8
	// viewer that negotiated no authentication.
	rfbHandshakeBytes = 14
	rfbSetPixelFormat = 0
	rfbSetEncodings   = 2
	rfbEncodingH264   = 50
)

// withoutH264 removes H.264 from the encodings the viewer offers. The Xvnc in
// jlesage/firefox-esr uses it when offered, which leaves noVNC with a corrupted
// screen, and has no option to turn it off. Only the first SetEncodings is
// edited, in place, and everything after it passes through untouched.
type withoutH264 struct {
	io.ReadWriteCloser
	handshake int
	pending   []byte
	done      bool
}

func newWithoutH264(stream io.ReadWriteCloser) *withoutH264 {
	return &withoutH264{ReadWriteCloser: stream, handshake: rfbHandshakeBytes}
}

func (f *withoutH264) Write(p []byte) (int, error) {
	total := len(p)
	// The server waits for each handshake step, so these are never held back.
	if n := min(f.handshake, len(p)); n > 0 {
		if _, err := f.ReadWriteCloser.Write(p[:n]); err != nil {
			return 0, err
		}
		f.handshake -= n
		p = p[n:]
	}
	if !f.done {
		f.pending = append(f.pending, p...)
		p = f.filter()
	}
	if len(p) > 0 {
		if _, err := f.ReadWriteCloser.Write(p); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// filter returns the bytes that are ready to forward and keeps an incomplete
// message for the next call.
func (f *withoutH264) filter() []byte {
	var ready []byte
	for len(f.pending) > 0 {
		var size int
		switch f.pending[0] {
		case rfbSetPixelFormat:
			size = 20
		case rfbSetEncodings:
			if len(f.pending) < 4 {
				return ready
			}
			size = 4 + 4*int(binary.BigEndian.Uint16(f.pending[2:]))
		default:
			// Not the start of session that noVNC sends: leave the rest alone.
			f.done = true
			ready = append(ready, f.pending...)
			f.pending = nil
			return ready
		}
		if len(f.pending) < size {
			return ready
		}
		message := f.pending[:size]
		if message[0] == rfbSetEncodings {
			for i := 4; i < size; i += 4 {
				if binary.BigEndian.Uint32(message[i:]) == rfbEncodingH264 {
					binary.BigEndian.PutUint32(message[i:], 0) // Raw
				}
			}
			f.done = true
			ready = append(ready, f.pending...)
			f.pending = nil
			return ready
		}
		ready = append(ready, message...)
		f.pending = f.pending[size:]
	}
	return ready
}
