package volumebrowser

import (
	"crypto/rand"
	"io"
	"os"
	"path"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// The volume itself may be a mount. Below that root stay on the same
// filesystem and reject all symlinks, including links back into the volume.
func openParent(root, parent string) (int, error) {
	if !path.IsAbs(root) || path.Clean(root) == "/" {
		return -1, unix.EINVAL
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{
		Flags:   unix.O_DIRECTORY | unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil || parent == "/" {
		return fd, err
	}
	defer unix.Close(fd)
	return openAt(fd, strings.TrimPrefix(parent, "/"), unix.O_DIRECTORY|unix.O_PATH)
}

func openAt(dir int, name string, flags uint64) (int, error) {
	return unix.Openat2(dir, name, &unix.OpenHow{
		Flags:   flags | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
}

// CreateDirectory creates missing components below an existing volume directory.
// Existing directories are opened only for traversal, never chmod'ed or chown'ed.
func CreateDirectory(root, parent, relative string) error {
	if err := ValidatePath(parent, relative); err != nil {
		return err
	}
	dir, err := openParent(root, parent)
	if err != nil {
		return err
	}
	defer func() { unix.Close(dir) }()
	for name := range strings.SplitSeq(relative, "/") {
		next, err := openAt(dir, name, unix.O_DIRECTORY|unix.O_PATH)
		if err == unix.ENOENT {
			if err := makeDirectory(dir, name); err != nil && err != unix.EEXIST {
				return err
			}
			// Another writer may have created the name first. Validate it too.
			next, err = openAt(dir, name, unix.O_DIRECTORY|unix.O_PATH)
		}
		if err != nil {
			return err
		}
		unix.Close(dir)
		dir = next
	}
	return nil
}

func makeDirectory(dir int, name string) error {
	var parent unix.Stat_t
	if err := unix.Fstat(dir, &parent); err != nil {
		return err
	}
	if parent.Mode&0222 == 0 {
		return unix.EACCES
	}
	tmp := ".portainer-" + rand.Text()
	if err := unix.Mkdirat(dir, tmp, 0700); err != nil {
		return err
	}
	fd, err := openAt(dir, tmp, unix.O_DIRECTORY|unix.O_RDONLY)
	if err == nil {
		if err = verifyFreshTempDir(fd); err == nil {
			err = inherit(fd, &parent, 0775)
		}
		unix.Close(fd)
	}
	if err == nil {
		err = unix.Renameat2(dir, tmp, dir, name, unix.RENAME_NOREPLACE)
	}
	if err != nil {
		unix.Unlinkat(dir, tmp, unix.AT_REMOVEDIR)
	}
	return err
}

// verifyFreshTempDir ensures the opened temporary directory still matches a
// newly created, empty 0700 directory owned by this process before changing
// ownership/mode, preventing a non-root parent owner from swapping in a
// private directory between Mkdirat and openAt.
func verifyFreshTempDir(fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR ||
		st.Uid != uint32(os.Geteuid()) ||
		st.Gid != uint32(os.Getegid()) ||
		st.Mode&07077 != 0 {
		return unix.EPERM
	}
	buf := make([]byte, 4096)
	for {
		n, err := unix.ReadDirent(fd, buf)
		if err != nil {
			return err
		}
		if n <= 0 {
			return nil
		}
		_, _, names := syscall.ParseDirent(buf[:n], -1, nil)
		if len(names) > 0 {
			return unix.EPERM
		}
	}
}

// Apply ownership before mode to avoid exposing intermediate file contents.
// Never copy special permission bits or grant write access to other users.
func inherit(fd int, source *unix.Stat_t, mask uint32) error {
	var current unix.Stat_t
	if err := unix.Fstat(fd, &current); err != nil {
		return err
	}
	if current.Uid != source.Uid || current.Gid != source.Gid {
		if err := unix.Fchown(fd, int(source.Uid), int(source.Gid)); err != nil {
			return err
		}
	}
	return unix.Fchmod(fd, source.Mode&mask)
}

// O_PATH avoids opening devices or blocking on FIFOs while inspecting the target.
func regularFile(dir int, name string) (unix.Stat_t, error) {
	var info unix.Stat_t
	fd, err := openAt(dir, name, unix.O_PATH)
	if err != nil {
		return info, err
	}
	defer unix.Close(fd)
	if err := unix.Fstat(fd, &info); err != nil {
		return info, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Nlink != 1 {
		return info, unix.EEXIST
	}
	return info, nil
}

// WriteFile publishes a completed upload in one rename, preserving a previous
// file on errors. New files inherit the containing directory's owner and group.
func WriteFile(root, parent, name string, src io.Reader) error {
	if err := ValidateFile(parent, name); err != nil {
		return err
	}
	dir, err := openParent(root, parent)
	if err != nil {
		return err
	}
	defer unix.Close(dir)

	var source unix.Stat_t
	if err := unix.Fstat(dir, &source); err != nil {
		return err
	}
	if source.Mode&0222 == 0 {
		return unix.EACCES
	}
	mask := uint32(0664)
	before, err := regularFile(dir, name)
	replace := err == nil
	if replace {
		if before.Mode&0222 == 0 {
			return unix.EACCES
		}
		source = before
		mask = 0775
	} else if err != unix.ENOENT {
		return err
	}

	tmp := ".portainer-" + rand.Text()
	fd, err := unix.Openat(dir, tmp, unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_WRONLY|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	del := true
	defer func() {
		if del {
			unix.Unlinkat(dir, tmp, 0)
		}
	}()
	file := os.NewFile(uintptr(fd), tmp)
	if _, err = io.Copy(file, src); err == nil {
		err = file.Sync()
	}
	if err == nil {
		err = inherit(fd, &source, mask)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if replace {
		var current unix.Stat_t
		current, err = regularFile(dir, name)
		if err != nil {
			return err
		}
		if before.Ino != current.Ino || before.Ctim != current.Ctim {
			return unix.EEXIST
		}
		err = unix.Renameat(dir, tmp, dir, name)
	} else {
		err = unix.Renameat2(dir, tmp, dir, name, unix.RENAME_NOREPLACE)
	}
	del = err != nil
	return err
}
