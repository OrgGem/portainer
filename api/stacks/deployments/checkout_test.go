package deployments

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/stretchr/testify/require"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filesystem.JoinPaths(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
}

func requireFile(t *testing.T, root, name, content string) {
	t.Helper()
	got, err := os.ReadFile(filesystem.JoinPaths(root, name))
	require.NoError(t, err)
	require.Equal(t, content, string(got))
}

func swapDirs(t *testing.T, old, next map[string]string) (project, checkout, backup string) {
	t.Helper()
	root := t.TempDir()
	project = filesystem.JoinPaths(root, "project")
	checkout = filesystem.JoinPaths(root, "checkout")
	backup = filesystem.JoinPaths(root, "backup")
	writeTree(t, project, old)
	writeTree(t, checkout, next)
	return project, checkout, backup
}

func TestInstallCheckout(t *testing.T) {
	old := map[string]string{
		"compose.yaml":      "old",
		"config/app.conf":   "old",
		"config/local.conf": "hand made",
		"data/db/000":       "rows",
		".env":              "SECRET=1",
	}
	next := map[string]string{"compose.yaml": "new", "config/app.conf": "new", "added/file": "new"}

	t.Run("keeps what Git does not manage", func(t *testing.T) {
		project, checkout, backup := swapDirs(t, old, next)
		mounted, err := os.Stat(filesystem.JoinPaths(project, "data"))
		require.NoError(t, err)

		_, err = InstallCheckout(project, checkout, backup)
		require.NoError(t, err)

		requireFile(t, project, "compose.yaml", "new")
		requireFile(t, project, "config/app.conf", "new")
		requireFile(t, project, "config/local.conf", "hand made")
		requireFile(t, project, "data/db/000", "rows")
		requireFile(t, project, ".env", "SECRET=1")
		// The directory itself moves, so a running container keeps its mount.
		kept, err := os.Stat(filesystem.JoinPaths(project, "data"))
		require.NoError(t, err)
		require.True(t, os.SameFile(mounted, kept))
		require.NoError(t, os.RemoveAll(backup))
		requireFile(t, project, "data/db/000", "rows")
	})

	t.Run("restore returns every local file", func(t *testing.T) {
		project, checkout, backup := swapDirs(t, old, next)
		restore, err := InstallCheckout(project, checkout, backup)
		require.NoError(t, err)
		// Containers of the failed deployment wrote to old and new directories.
		writeTree(t, project, map[string]string{"data/db/001": "more", "added/runtime": "state", "fresh/state": "state"})

		require.NoError(t, restore())

		requireFile(t, project, "compose.yaml", "old")
		requireFile(t, project, "config/app.conf", "old")
		requireFile(t, project, "config/local.conf", "hand made")
		requireFile(t, project, "data/db/000", "rows")
		requireFile(t, project, "data/db/001", "more")
		requireFile(t, project, "added/runtime", "state")
		requireFile(t, project, "fresh/state", "state")
		require.NoFileExists(t, filesystem.JoinPaths(project, "added/file"))
		require.NoDirExists(t, backup)
		requireFile(t, checkout, "compose.yaml", "new")
	})

	t.Run("refuses to replace a local directory with a file", func(t *testing.T) {
		project, checkout, backup := swapDirs(t,
			map[string]string{"compose.yaml": "old", "a/keep": "kept", "data/db": "rows"},
			map[string]string{"compose.yaml": "new", "data": "file"})

		_, err := InstallCheckout(project, checkout, backup)
		require.ErrorIs(t, err, ErrKeepFiles)
		require.NotErrorIs(t, err, ErrCheckoutRecovery)

		requireFile(t, project, "compose.yaml", "old")
		requireFile(t, project, "a/keep", "kept")
		requireFile(t, project, "data/db", "rows")
		require.NoDirExists(t, backup)
	})

	t.Run("does not carry a linked env file", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on Windows")
		}
		project, checkout, backup := swapDirs(t, map[string]string{"compose.yaml": "old"}, map[string]string{"compose.yaml": "new"})
		require.NoError(t, os.Symlink("/etc/passwd", filesystem.JoinPaths(project, ".env")))
		require.NoError(t, os.Symlink("/etc/passwd", filesystem.JoinPaths(project, "stack.env")))
		require.NoError(t, os.Symlink("compose.yaml", filesystem.JoinPaths(project, "link")))

		_, err := InstallCheckout(project, checkout, backup)
		require.NoError(t, err)

		for _, name := range []string{".env", "stack.env"} {
			_, err := os.Lstat(filesystem.JoinPaths(project, name))
			require.ErrorIs(t, err, os.ErrNotExist)
		}
		target, err := os.Readlink(filesystem.JoinPaths(project, "link"))
		require.NoError(t, err)
		require.Equal(t, "compose.yaml", target)
	})
}
