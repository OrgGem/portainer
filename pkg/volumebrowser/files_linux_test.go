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
