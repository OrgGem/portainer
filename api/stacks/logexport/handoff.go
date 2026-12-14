package logexport

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

// The caller supplies only an operator-configured Docker path. A round trip
// through a private, unpredictable file proves both mounts see the same data.
func (h *Host) VerifyBind(path string, check func(name, nonce string) error) error {
	if h == nil || !safeRoot.MatchString(path) || filepath.Clean(path) != path || path == "/" {
		return ErrStorage
	}
	name, nonce := ".portainer-check-"+uuid.NewString(), uuid.NewString()
	f, err := h.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return ErrStorage
	}
	defer func() { _ = f.Close(); _ = h.root.Remove(name) }()
	if err := check(name, nonce); err != nil {
		return err
	}
	buf := make([]byte, len(nonce))
	if _, err := f.ReadAt(buf, 0); err != nil || string(buf) != nonce {
		return ErrStorage
	}
	return nil
}

// A direct file sink bypasses Send's byte reservation when Portainer is
// offline. Only accept a filesystem whose entire capacity fits the budget.
func (h *Host) CollectorRoom() (int64, error) {
	if h == nil {
		return 0, ErrStorage
	}
	info, err := h.root.Stat(".")
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return 0, ErrStorage
	}
	f, err := h.root.Open(".")
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	free, err := boundedSpace(f, h.limit)
	if err != nil {
		return 0, err
	}
	return min(h.RemainingBytes(), free), nil
}

// No new legacy deliveries may be started while the supervisor drains this
// writer. Close stdin, then wait for Vector to flush and exit.
func (h *Host) Drain(ctx context.Context) error {
	h.mu.Lock()
	done := h.writerDone
	cancel := h.cancel
	if h.input != nil {
		_ = h.input.Close()
	}
	h.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
			if cancel != nil {
				cancel()
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
			return ErrCollector
		}
	}
	if h.failed.Load() {
		return ErrCollector
	}
	h.measure()
	return nil
}
