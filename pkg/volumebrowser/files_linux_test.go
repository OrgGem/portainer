package volumebrowser

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestCreateDirectoryInheritsContainerPermissions(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "app")
	require.NoError(t, os.Mkdir(base, 0700))
	if os.Geteuid() == 0 {
		// Exercise a volume owned by a non-root workload when running as the Agent.
		require.NoError(t, os.Chown(base, 12001, 12002))
	}
	require.NoError(t, os.Chmod(base, 0777))
	var parent unix.Stat_t
	require.NoError(t, unix.Stat(base, &parent))

	const nested = "test_sub1/test_sub_sub1/final_sub_directory"
	require.NoError(t, CreateDirectory(root, "/app", nested))
	require.NoError(t, CreateDirectory(root, "/", "app/"+nested))
	leaf := filepath.Join(base, nested)
	require.NoError(t, WriteFile(root, "/app/"+nested, "note.txt", strings.NewReader("text")))
	for name, mode := range map[string]uint32{
		base:                             0777,
		filepath.Join(base, "test_sub1"): 0775,
		filepath.Dir(leaf):               0775,
		leaf:                             0775,
		filepath.Join(leaf, "note.txt"):  0664,
	} {
		var st unix.Stat_t
		require.NoError(t, unix.Stat(name, &st))
		require.Equal(t, parent.Uid, st.Uid, name)
		require.Equal(t, parent.Gid, st.Gid, name)
		require.Equal(t, mode, st.Mode&07777, name)
	}
}

func TestCreateDirectorySharedPrefix(t *testing.T) {
	root := t.TempDir()
	const count = 8
	results := make(chan error, count)
	for range count {
		go func() { results <- CreateDirectory(root, "/", "shared/nested") }()
	}
	for range count {
		require.NoError(t, <-results)
	}
	require.DirExists(t, filepath.Join(root, "shared/nested"))
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestVolumeWritesRequireExistingRealDirectories(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "file"), []byte("original"), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "read-only"), 0555))
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(root, "link")))
	require.NoError(t, os.Symlink("read-only", filepath.Join(root, "internal-link")))
	for _, parent := range []string{"/missing", "/file", "/link", "/internal-link", "/read-only", "/.."} {
		require.Error(t, CreateDirectory(root, parent, "a/b"), parent)
		require.Error(t, WriteFile(root, parent, "a", strings.NewReader("text")), parent)
	}
	for _, relative := range []string{"file", "file/b", "link/b", "internal-link/b", "bad/../x", "bad//x"} {
		require.Error(t, CreateDirectory(root, "/", relative), relative)
	}
	require.Error(t, WriteFile(root, "/", "nested/file", strings.NewReader("")))
	require.NoDirExists(t, filepath.Join(root, "missing"))
	require.NoDirExists(t, filepath.Join(root, "bad"))
	require.Error(t, CreateDirectory(filepath.Join(root, "link"), "/", "a"))
}

func TestOpenParentStaysOnVolumeMount(t *testing.T) {
	var dev, shm unix.Stat_t
	if unix.Stat("/dev", &dev) != nil || unix.Stat("/dev/shm", &shm) != nil || dev.Dev == shm.Dev {
		t.Skip("no distinct tmpfs mount")
	}
	fd, err := openParent("/dev", "/shm")
	if err == nil {
		unix.Close(fd)
	}
	require.ErrorIs(t, err, unix.EXDEV)
}

func TestWriteFileReplacesOnlyCompleteUploads(t *testing.T) {
	root := t.TempDir()
	const name = "app.conf"
	dest := filepath.Join(root, name)
	require.NoError(t, os.WriteFile(dest, []byte("initial text"), 0600))
	require.NoError(t, os.Chmod(dest, 0750))
	for _, target := range []string{name, "new.conf"} {
		src := io.MultiReader(strings.NewReader("incomplete"), iotest.ErrReader(io.ErrUnexpectedEOF))
		require.ErrorIs(t, WriteFile(root, "/", target, src), io.ErrUnexpectedEOF)
	}
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	old, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "initial text", string(old))

	for _, value := range []string{"short", ""} {
		require.NoError(t, WriteFile(root, "/", name, strings.NewReader(value)))
		data, err := os.ReadFile(dest)
		require.NoError(t, err)
		require.Equal(t, value, string(data))
		info, err := os.Stat(dest)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0750), info.Mode().Perm())
	}
}

func TestWriteFileRefusesNonRegularOrSharedTargets(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "original")
	require.NoError(t, os.WriteFile(original, []byte("original"), 0600))
	require.NoError(t, os.Link(original, filepath.Join(root, "hardlink")))
	require.NoError(t, os.Symlink("original", filepath.Join(root, "link")))
	require.NoError(t, unix.Mkfifo(filepath.Join(root, "fifo"), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "folder"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "read-only"), nil, 0400))
	for _, name := range []string{"hardlink", "link", "fifo", "folder", "read-only"} {
		require.Error(t, WriteFile(root, "/", name, strings.NewReader("new")), name)
	}
	data, err := os.ReadFile(original)
	require.NoError(t, err)
	require.Equal(t, "original", string(data))
}

func TestVerifyFreshTempDirRejectsNonEmptyOrWideMode(t *testing.T) {
	root := t.TempDir()
	openDir := func(p string) int {
		t.Helper()
		fd, err := unix.Open(p, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC, 0)
		require.NoError(t, err)
		t.Cleanup(func() { _ = unix.Close(fd) })
		return fd
	}

	fresh := filepath.Join(root, "fresh")
	require.NoError(t, os.Mkdir(fresh, 0700))
	require.NoError(t, verifyFreshTempDir(openDir(fresh)))

	nonEmpty := filepath.Join(root, "non-empty")
	require.NoError(t, os.Mkdir(nonEmpty, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(nonEmpty, "secret"), []byte("x"), 0600))
	require.ErrorIs(t, verifyFreshTempDir(openDir(nonEmpty)), unix.EPERM)

	wide := filepath.Join(root, "wide")
	require.NoError(t, os.Mkdir(wide, 0755))
	require.NoError(t, os.Chmod(wide, 0755))
	require.ErrorIs(t, verifyFreshTempDir(openDir(wide)), unix.EPERM)
}

func TestListOpenRenameAndDeleteVolumeEntries(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("keep"), 0600))

	require.NoError(t, CreateDirectory(root, "/", "sub/deep"))
	require.NoError(t, WriteFile(root, "/", "alpha.txt", strings.NewReader("hello world")))
	require.NoError(t, WriteFile(root, "/sub", "notes.conf", strings.NewReader("k=v")))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "escape-dir")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "escape-file")))
	require.NoError(t, unix.Mkfifo(filepath.Join(root, "pipe"), 0600))

	// List root: directories first, symlinks reported as non-dir.
	entries, err := ListDirectory(root, "/")
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	require.Equal(t, "sub", entries[0].Name)
	require.True(t, entries[0].Dir)
	for _, e := range entries {
		if e.Name == "escape-dir" {
			require.False(t, e.Dir)
		}
	}

	// OpenFile reads regular files (with or without leading '/') and rejects symlinks, dirs, FIFOs.
	for _, p := range []string{"alpha.txt", "/alpha.txt"} {
		opened, err := OpenFile(root, p)
		require.NoError(t, err, p)
		data, err := io.ReadAll(opened.File)
		_ = opened.File.Close()
		require.NoError(t, err)
		require.Equal(t, "hello world", string(data))
		require.Equal(t, int64(len("hello world")), opened.Size)
	}
	for _, bad := range []string{"/", "/sub", "/escape-file", "/escape-dir/secret.txt", "/pipe", "/missing"} {
		opened, err := OpenFile(root, bad)
		if opened != nil {
			_ = opened.File.Close()
		}
		require.Error(t, err, bad)
	}

	// Rename succeeds with RENAME_NOREPLACE and rejects existing target or symlink source.
	require.NoError(t, Rename(root, "alpha.txt", "beta.txt"))
	require.FileExists(t, filepath.Join(root, "beta.txt"))
	require.NoFileExists(t, filepath.Join(root, "alpha.txt"))
	require.NoError(t, WriteFile(root, "/", "existing.txt", strings.NewReader("stay")))
	require.ErrorIs(t, Rename(root, "beta.txt", "existing.txt"), unix.EEXIST)
	require.Error(t, Rename(root, "escape-file", "moved-link"))
	require.Error(t, Rename(root, "escape-dir/secret.txt", "stolen.txt"))

	// Delete removes symlink itself without touching outside target, removes file and nested dir, and refuses root.
	require.Error(t, Delete(root, "/"))
	require.NoError(t, Delete(root, "escape-dir"))
	require.NoError(t, Delete(root, "escape-file"))
	require.FileExists(t, filepath.Join(outside, "secret.txt"))
	require.NoError(t, Delete(root, "/sub"))
	require.NoDirExists(t, filepath.Join(root, "sub"))
	require.NoError(t, Delete(root, "beta.txt"))
	require.NoFileExists(t, filepath.Join(root, "beta.txt"))

	// Empty directory lists as empty non-nil slice.
	require.NoError(t, CreateDirectory(root, "/", "empty"))
	empty, err := ListDirectory(root, "/empty")
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)
}

func TestReplaceExistingFileSupportsColonsAndRefusesMissingFiles(t *testing.T) {
	root := t.TempDir()
	colonDir := filepath.Join(root, "v1:prod")
	require.NoError(t, os.Mkdir(colonDir, 0750))
	target := filepath.Join(colonDir, "backup-12:00.conf")
	require.NoError(t, os.WriteFile(target, []byte("old"), 0640))

	require.NoError(t, ReplaceExistingFile(root, "/v1:prod/backup-12:00.conf", strings.NewReader("updated")))
	got, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "updated", string(got))
	info, err := os.Stat(target)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0640), info.Mode().Perm())

	// Must not create a deleted/missing file.
	require.ErrorIs(t, ReplaceExistingFile(root, "/v1:prod/missing.conf", strings.NewReader("x")), unix.ENOENT)
	require.NoFileExists(t, filepath.Join(colonDir, "missing.conf"))

	// Rejects symlinks and invalid paths cleanly with ErrInvalidPath.
	require.NoError(t, os.Symlink(target, filepath.Join(colonDir, "link.conf")))
	require.Error(t, ReplaceExistingFile(root, "/v1:prod/link.conf", strings.NewReader("x")))
	require.ErrorIs(t, ReplaceExistingFile(root, "/v1:prod/../escape.conf", strings.NewReader("x")), ErrInvalidPath)
}
