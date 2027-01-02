package imagesync

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/portainer/portainer/api/logs"
)

// Receive loads a stream into the daemon, letting it set only the expected
// tags, and then checks that each of them names the image that was sent.
// progress counts what arrives.
func Receive(ctx context.Context, target *Engine, body io.Reader, tags []string, identity string, progress *Progress) error {
	buffered := bufio.NewReader(counter{body, &progress.Wire})
	var source io.Reader = buffered
	if magic, _ := buffered.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		zip, err := gzip.NewReader(buffered)
		if err != nil {
			return err
		}
		defer logs.CloseAndLogErr(zip)
		source = zip
	}
	source = counter{source, &progress.Sent}
	archive := pipe(func(w io.Writer) error { return rewrite(w, source, nil, restrictNames(tags)) })
	defer logs.CloseAndLogErr(archive)
	if err := target.Load(ctx, archive); err != nil {
		return err
	}
	return Verify(ctx, target, tags, identity)
}

// Verify checks that every tag names the expected image.
func Verify(ctx context.Context, target *Engine, tags []string, identity string) error {
	if len(tags) == 0 {
		return errors.New("no tag to check")
	}
	for _, tag := range tags {
		image, err := target.Image(ctx, tag)
		if err != nil {
			return err
		}
		if image == nil || image.Identity() != identity {
			return fmt.Errorf("%s on this host is not the image that was sent", tag)
		}
	}
	return nil
}
