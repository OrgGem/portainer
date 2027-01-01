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
