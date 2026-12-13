package logexport

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

// PublishReplay never appends to a file that the live sink may have open.
// A retry after publication but before the DB commit must reproduce the same
// bytes, including repeated rows. Never replace a conflicting segment.
func (h *Host) PublishReplay(ctx context.Context, name string, data []byte) error {
	if !filepath.IsLocal(name) || len(data) == 0 || len(data) > MaxJobBytes || len(name) > 1024 {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if st, err := h.root.Lstat(name); err == nil {
		if !st.Mode().IsRegular() || st.Size() != int64(len(data)) {
			return ErrConflict
		}
		b, err := h.root.ReadFile(name)
		if err != nil || !bytes.Equal(data, b) {
			return ErrConflict
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrStorage
	}
	if err := h.root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return ErrStorage
	}
	n := int64(len(data))
	if h.budget.Add(-n) < 0 {
		h.budget.Add(n)
		return ErrStorage
	}
	published := false
	defer func() {
		if !published {
			h.budget.Add(n)
		}
	}()
	tmp := name + "." + uuid.NewString() + ".partial"
	f, err := h.root.OpenFile(tmp, os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
	if err != nil {
		return ErrStorage
	}
	defer func() { _ = h.root.Remove(tmp) }()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || ctx.Err() != nil || h.root.Link(tmp, name) != nil {
		return ErrStorage
	}
	published = true
	return nil
}
