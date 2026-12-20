package logexport

import (
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func singleArchiveFile(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1 && info.Mode().IsRegular()
}

// os.Root resolves symlinks inside the root. Open only the validated basename
// relative to the pinned day directory and never block if replaced by a FIFO.
func openArchiveFile(_ *os.Root, dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
