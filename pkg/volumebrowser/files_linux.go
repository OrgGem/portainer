package volumebrowser

import (
	"cmp"
	"crypto/rand"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type FileEntry struct {
	Name    string `json:"Name"`
	Size    int64  `json:"Size"`
	ModTime int64  `json:"ModTime"`
	Dir     bool   `json:"Dir"`
}

type OpenedFile struct {
	File    *os.File
	Name    string
	Size    int64
	ModTime time.Time
}

// OpenRoot verifies that root is an existing, symlink-free directory that can
// serve as a volume root.
func OpenRoot(root string) error {
	fd, err := openDir(root, "", unix.O_PATH)
	if err != nil {
		return err
	}
	return unix.Close(fd)
}

// The volume itself may be a mount. Below that root stay on the same
// filesystem and reject all symlinks, including links back into the volume.
func openDir(root, relPath string, flags uint64) (int, error) {
	if !path.IsAbs(root) || path.Clean(root) == "/" {
		return -1, unix.EINVAL
	}
	if relPath == "" {
		return unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{
			Flags:   unix.O_DIRECTORY | flags | unix.O_CLOEXEC,
			Resolve: unix.RESOLVE_NO_SYMLINKS,
		})
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{
		Flags:   unix.O_DIRECTORY | unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return -1, err
	}
	defer unix.Close(fd)
	return openAt(fd, relPath, unix.O_DIRECTORY|flags)
}

func openParent(root, parent string) (int, error) {
	if parent == "/" {
		return openDir(root, "", unix.O_PATH)
	}
	return openDir(root, strings.TrimPrefix(parent, "/"), unix.O_PATH)
}

func splitRelPath(rel string) (string, string) {
	if idx := strings.LastIndex(rel, "/"); idx >= 0 {
		return rel[:idx], rel[idx+1:]
	}
	return "", rel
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
	return writeFileInDir(dir, name, src, false)
}

// ReplaceExistingFile atomically replaces an existing regular file inside root
// without creating a new file if it was deleted concurrently. It validates the
// path with ParseExistingPath so valid existing files (e.g. names containing
// ":" or spaces) can be edited and saved consistently after being opened.
func ReplaceExistingFile(root, rawPath string, src io.Reader) error {
	rel, err := ParseExistingPath(rawPath, false)
	if err != nil {
		return err
	}
	parent, name := splitRelPath(rel)
	dir, err := openDir(root, parent, unix.O_PATH)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	return writeFileInDir(dir, name, src, true)
}

func writeFileInDir(dir int, name string, src io.Reader, mustExist bool) error {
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
	} else if mustExist || err != unix.ENOENT {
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

// ListDirectory lists entries in a directory strictly inside root without
// following symlinks or crossing mount points.
func ListDirectory(root, rawPath string) ([]FileEntry, error) {
	rel, err := ParseExistingPath(rawPath, true)
	if err != nil {
		return nil, err
	}
	dirFD, err := openDir(root, rel, unix.O_RDONLY)
	if err != nil {
		return nil, err
	}
	dirFile := os.NewFile(uintptr(dirFD), "dir")
	defer dirFile.Close()

	dirEntries, err := dirFile.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	entries := make([]FileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		var st unix.Stat_t
		if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if err == unix.ENOENT {
				continue
			}
			return nil, err
		}
		entries = append(entries, FileEntry{
			Name:    name,
			Size:    st.Size,
			ModTime: st.Mtim.Sec,
			Dir:     st.Mode&unix.S_IFMT == unix.S_IFDIR,
		})
	}
	slices.SortFunc(entries, func(a, b FileEntry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return entries, nil
}

// OpenFile opens an existing regular file strictly inside root for reading,
// rejecting directories, symlinks, FIFOs, devices, and nested mounts.
func OpenFile(root, rawPath string) (*OpenedFile, error) {
	rel, err := ParseExistingPath(rawPath, false)
	if err != nil {
		return nil, err
	}
	parent, name := splitRelPath(rel)
	dirFD, err := openDir(root, parent, unix.O_PATH)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dirFD)

	// Inspect with O_PATH first so FIFOs never block and devices are never opened.
	pathFD, err := openAt(dirFD, name, unix.O_PATH)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	err = unix.Fstat(pathFD, &st)
	_ = unix.Close(pathFD)
	if err != nil {
		return nil, err
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
	case unix.S_IFDIR:
		return nil, unix.EISDIR
	case unix.S_IFLNK:
		return nil, unix.ELOOP
	default:
		return nil, unix.EEXIST
	}

	fd, err := openAt(dirFD, name, unix.O_RDONLY|unix.O_NONBLOCK)
	if err != nil {
		return nil, err
	}
	var opened unix.Stat_t
	if err := unix.Fstat(fd, &opened); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	if opened.Mode&unix.S_IFMT != unix.S_IFREG {
		_ = unix.Close(fd)
		return nil, unix.EEXIST
	}
	return &OpenedFile{
		File:    os.NewFile(uintptr(fd), name),
		Name:    name,
		Size:    opened.Size,
		ModTime: time.Unix(opened.Mtim.Sec, opened.Mtim.Nsec),
	}, nil
}

// Rename atomically renames an entry strictly inside root without overwriting
// an existing target, following symlinks, or crossing mount points.
func Rename(root, rawOldPath, rawNewPath string) error {
	oldRel, err := ParseExistingPath(rawOldPath, false)
	if err != nil {
		return err
	}
	newRel, err := ParseNewPath(rawNewPath)
	if err != nil {
		return err
	}
	oldParent, oldName := splitRelPath(oldRel)
	newParent, newName := splitRelPath(newRel)

	oldDirFD, err := openDir(root, oldParent, unix.O_PATH)
	if err != nil {
		return err
	}
	defer unix.Close(oldDirFD)

	var oldDirStat unix.Stat_t
	if err := unix.Fstat(oldDirFD, &oldDirStat); err != nil {
		return err
	}
	if oldDirStat.Mode&0222 == 0 {
		return unix.EACCES
	}

	// Verify source exists, is not a symlink, and is on the same filesystem.
	srcFD, err := openAt(oldDirFD, oldName, unix.O_PATH)
	if err != nil {
		return err
	}
	_ = unix.Close(srcFD)

	if oldRel == newRel {
		return nil
	}

	newDirFD, err := openDir(root, newParent, unix.O_PATH)
	if err != nil {
		return err
	}
	defer unix.Close(newDirFD)

	var newDirStat unix.Stat_t
	if err := unix.Fstat(newDirFD, &newDirStat); err != nil {
		return err
	}
	if newDirStat.Mode&0222 == 0 {
		return unix.EACCES
	}
	if oldDirStat.Dev != newDirStat.Dev {
		return unix.EXDEV
	}

	return unix.Renameat2(oldDirFD, oldName, newDirFD, newName, unix.RENAME_NOREPLACE)
}

// Delete removes a file, symlink entry, or directory tree strictly inside root
// without following symlinks or crossing mount points.
func Delete(root, rawPath string) error {
	rel, err := ParseExistingPath(rawPath, false)
	if err != nil {
		return err
	}
	parent, name := splitRelPath(rel)
	parentFD, err := openDir(root, parent, unix.O_PATH)
	if err != nil {
		return err
	}
	defer unix.Close(parentFD)

	var parentStat unix.Stat_t
	if err := unix.Fstat(parentFD, &parentStat); err != nil {
		return err
	}
	if parentStat.Mode&0222 == 0 {
		return unix.EACCES
	}

	var st unix.Stat_t
	if err := unix.Fstatat(parentFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if st.Dev != parentStat.Dev {
		return unix.EXDEV
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return unix.Unlinkat(parentFD, name, 0)
	}
	return removeDirRecursive(parentFD, name, parentStat.Dev, 0)
}

func removeDirRecursive(parentFD int, name string, expectedDev uint64, depth int) error {
	if depth > 64 {
		return unix.ELOOP
	}
	dirFD, err := openAt(parentFD, name, unix.O_DIRECTORY|unix.O_RDONLY)
	if err != nil {
		return err
	}
	dirFile := os.NewFile(uintptr(dirFD), name)
	var dirStat unix.Stat_t
	if err := unix.Fstat(dirFD, &dirStat); err != nil {
		_ = dirFile.Close()
		return err
	}
	if dirStat.Dev != expectedDev {
		_ = dirFile.Close()
		return unix.EXDEV
	}
	if dirStat.Mode&0222 == 0 {
		_ = dirFile.Close()
		return unix.EACCES
	}

	entries, err := dirFile.ReadDir(-1)
	if err != nil {
		_ = dirFile.Close()
		return err
	}
	for _, de := range entries {
		childName := de.Name()
		var childStat unix.Stat_t
		if err := unix.Fstatat(dirFD, childName, &childStat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if err == unix.ENOENT {
				continue
			}
			_ = dirFile.Close()
			return err
		}
		if childStat.Dev != expectedDev {
			_ = dirFile.Close()
			return unix.EXDEV
		}
		if childStat.Mode&unix.S_IFMT == unix.S_IFDIR {
			if err := removeDirRecursive(dirFD, childName, expectedDev, depth+1); err != nil {
				_ = dirFile.Close()
				return err
			}
		} else {
			if err := unix.Unlinkat(dirFD, childName, 0); err != nil && err != unix.ENOENT {
				_ = dirFile.Close()
				return err
			}
		}
	}
	if err := dirFile.Close(); err != nil {
		return err
	}
	return unix.Unlinkat(parentFD, name, unix.AT_REMOVEDIR)
}
