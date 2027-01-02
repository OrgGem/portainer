package imagesync

import (
	"compress/gzip"
	"context"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/portainer/portainer/api/logs"
)

// Progress counts one transfer. Sent and Total measure the image archive, so
// that their ratio is meaningful, and Wire the bytes put on the network.
type Progress struct {
	Sent  atomic.Int64
	Total atomic.Int64
	Wire  atomic.Int64
}

// Spec says what to read from the source daemon.
type Spec struct {
	// References name one image. They become its tags on the destination.
	References []string
	// Layers are the image's layers and Shared how many of the first ones the
	// destination already has.
	Layers []string
	Shared int
	// BytesPerSecond caps the network stream.
	BytesPerSecond int64
}

type counter struct {
	io.Reader
	n *atomic.Int64
}

func (c counter) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// limiter is a token bucket allowing bursts of a tenth of a second.
type limiter struct {
	ctx    context.Context
	reader io.Reader
	rate   float64
	tokens float64
	last   time.Time
}

// Limit holds reads to bytesPerSecond. Zero or less means no limit.
func Limit(ctx context.Context, r io.Reader, bytesPerSecond int64) io.Reader {
	if bytesPerSecond <= 0 {
		return r
	}
	return &limiter{ctx: ctx, reader: r, rate: float64(bytesPerSecond), last: time.Now()}
}

func (l *limiter) Read(p []byte) (int, error) {
	burst := max(l.rate/10, 4096)
	for {
		now := time.Now()
		l.tokens = min(l.tokens+now.Sub(l.last).Seconds()*l.rate, burst)
		l.last = now
		if l.tokens >= 1 {
			break
		}
		select {
		case <-l.ctx.Done():
			return 0, l.ctx.Err()
		case <-time.After(time.Duration((1 - l.tokens + burst/2) / l.rate * float64(time.Second))):
		}
	}
	n, err := l.reader.Read(p[:min(len(p), int(l.tokens))])
	l.tokens -= float64(n)
	return n, err
}

// pipe runs write in the background and returns what it writes. Closing the
// result stops the writer.
func pipe(write func(io.Writer) error) io.ReadCloser {
	reader, writer := io.Pipe()
	go func() {
		writer.CloseWithError(write(writer))
	}()
	return reader
}

type stream struct {
	io.Reader
	closers []io.Closer
}

func (s stream) Close() error {
	for _, closer := range s.closers {
		_ = closer.Close()
	}
	return nil
}

// Stream exports the image as the destination needs it: without the layers it
// holds, compressed when the source stores layers uncompressed, and no faster
// than the limit.
func Stream(ctx context.Context, source *Engine, spec Spec, progress *Progress) (io.ReadCloser, error) {
	info, err := source.Info(ctx)
	if err != nil {
		return nil, err
	}
	var drop map[string]bool
	switch {
	case source.Local:
		// Reading it once first gives an exact size and the layer file names.
		export, err := source.Export(ctx, spec.References)
		if err != nil {
			return nil, err
		}
		var total int64
		drop, total, err = planExport(export, spec.Shared)
		logs.CloseAndLogErr(export)
		if err != nil {
			return nil, err
		}
		progress.Total.Store(total)
	case info.Classic() && spec.Shared > 0:
		// A classic export names each layer file after its digest.
		files := make([]string, len(spec.Layers))
		for i, layer := range spec.Layers {
			files[i] = "blobs/" + strings.Replace(layer, ":", "/", 1)
		}
		drop = dropped(files, spec.Shared)
	}
	export, err := source.Export(ctx, spec.References)
	if err != nil {
		return nil, err
	}
	closers := []io.Closer{export}
	var body io.Reader = export
	if len(drop) > 0 {
		filtered := pipe(func(w io.Writer) error { return rewrite(w, export, drop, nil) })
		closers, body = append(closers, filtered), filtered
	}
	body = counter{body, &progress.Sent}
	if info.Classic() {
		raw := body
		compressed := pipe(func(w io.Writer) error {
			zip, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
			if err != nil {
				return err
			}
			if _, err := io.Copy(zip, raw); err != nil {
				return err
			}
			return zip.Close()
		})
		closers, body = append(closers, compressed), compressed
	}
	body = counter{Limit(ctx, body, spec.BytesPerSecond), &progress.Wire}
	return stream{body, closers}, nil
}
