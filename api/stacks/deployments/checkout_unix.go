//go:build unix

package deployments

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func inheritDirMode(dir *os.File, info os.FileInfo) error {
	stat := info.Sys().(*syscall.Stat_t)
	if err := dir.Chown(int(stat.Uid), int(stat.Gid)); err != nil {
		return err
	}
	return dir.Chmod(info.Mode())
}

// Open each parent beneath its own root before linking. Neither side can
// redirect a publication outside the stack by changing a parent symlink.
func linkEntry(from, to, rel string) error {
	parent := filepath.Dir(rel)
	open := func(tree string) (*os.File, error) {
		root, err := os.OpenRoot(tree)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return root.Open(parent)
	}
	src, err := open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := open(to)
	if err != nil {
		return err
	}
	defer dst.Close()
	name := filepath.Base(rel)
	return unix.Linkat(int(src.Fd()), name, int(dst.Fd()), name, 0)
}
