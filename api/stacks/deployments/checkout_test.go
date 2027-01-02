package deployments

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/portainer/portainer/api/filesystem"

	"github.com/go-git/go-git/v5/plumbing"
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

		_, err = installTestCheckout(project, checkout, backup, nil)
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
		restore, err := installTestCheckout(project, checkout, backup, nil)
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

		_, err := installTestCheckout(project, checkout, backup, nil)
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

		_, err := installTestCheckout(project, checkout, backup, nil)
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

// deletedByGit describes files as git.RemovedFiles does.
func deletedByGit(files map[string]string) map[string]plumbing.Hash {
	removed := map[string]plumbing.Hash{}
	for name, content := range files {
		removed[name] = plumbing.ComputeHash(plumbing.BlobObject, []byte(content))
	}
	return removed
}

func TestInstallCheckoutLeavesDeletedFiles(t *testing.T) {
	old := map[string]string{
		"compose.yaml":     "old",
		"src/main.go":      "main",
		"src/old.go":       "renamed away",
		"src/edited.go":    "changed on the host",
		"hooks/run.sh":     "hook",
		"data/.gitkeep":    "",
		"data/db/000":      "rows",
		"tools/a/b/gone":   "gone",
		"module/part/file": "part",
	}
	next := map[string]string{"compose.yaml": "new", "src/main.go": "main", "src/new.go": "renamed", "module": "now a file"}
	removed := deletedByGit(map[string]string{
		"src/old.go":       "renamed away",
		"src/edited.go":    "as committed",
		"hooks/run.sh":     "hook",
		"data/.gitkeep":    "",
		"tools/a/b/gone":   "gone",
		"module/part/file": "part",
		"never/there":      "x",
	})

	t.Run("after a deployment", func(t *testing.T) {
		project, checkout, backup := swapDirs(t, old, next)
		mounted, err := os.Stat(filesystem.JoinPaths(project, "data"))
		require.NoError(t, err)

		_, err = installTestCheckout(project, checkout, backup, removed)
		require.NoError(t, err)

		requireFile(t, project, "src/new.go", "renamed")
		requireFile(t, project, "module", "now a file")
		requireFile(t, project, "data/db/000", "rows")
		// Not what Git wrote any more, so it is no longer Git's to delete.
		requireFile(t, project, "src/edited.go", "changed on the host")
		for _, name := range []string{"src/old.go", "hooks/run.sh", "data/.gitkeep", "tools/a/b/gone"} {
			require.NoFileExists(t, filesystem.JoinPaths(project, name))
		}
		kept, err := os.Stat(filesystem.JoinPaths(project, "data"))
		require.NoError(t, err)
		require.True(t, os.SameFile(mounted, kept))
	})

	t.Run("after a failed deployment", func(t *testing.T) {
		project, checkout, backup := swapDirs(t, old, next)
		mounted, err := os.Stat(filesystem.JoinPaths(project, "data"))
		require.NoError(t, err)
		restore, err := installTestCheckout(project, checkout, backup, removed)
		require.NoError(t, err)

		require.NoError(t, restore())

		for name, content := range old {
			requireFile(t, project, name, content)
		}
		require.NoFileExists(t, filesystem.JoinPaths(project, "src/new.go"))
		kept, err := os.Stat(filesystem.JoinPaths(project, "data"))
		require.NoError(t, err)
		require.True(t, os.SameFile(mounted, kept))
	})

	t.Run("a linked directory is not followed", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on Windows")
		}
		outside := t.TempDir()
		writeTree(t, outside, map[string]string{"run.sh": "hook"})
		project, checkout, backup := swapDirs(t, map[string]string{"compose.yaml": "old"}, next)
		require.NoError(t, os.Symlink(outside, filesystem.JoinPaths(project, "hooks")))

		_, err := installTestCheckout(project, checkout, backup, removed)
		require.NoError(t, err)
		requireFile(t, outside, "run.sh", "hook")
	})

	t.Run("after a deployment that filled the removed paths", func(t *testing.T) {
		project, checkout, backup := swapDirs(t, old, next)
		restore, err := installTestCheckout(project, checkout, backup, removed)
		require.NoError(t, err)
		// Docker creates a directory where compose mounts a missing file, and a
		// container may write a file of its own.
		require.NoError(t, os.MkdirAll(filesystem.JoinPaths(project, "hooks/run.sh"), 0o700))
		writeTree(t, project, map[string]string{"src/old.go": "written by the new version", "data/db/001": "more"})

		require.NoError(t, restore())

		requireFile(t, project, "compose.yaml", "old")
		requireFile(t, project, "hooks/run.sh", "hook")
		requireFile(t, project, "src/old.go", "written by the new version")
		requireFile(t, project, "data/db/000", "rows")
		requireFile(t, project, "data/db/001", "more")
		require.NoDirExists(t, backup)
	})

	t.Run("a mounted directory keeps its mode when Git drops its only file", func(t *testing.T) {
		project, checkout, backup := swapDirs(t, map[string]string{"compose.yaml": "old", "uploads/.gitkeep": ""}, map[string]string{"compose.yaml": "new"})
		uploads := filesystem.JoinPaths(project, "uploads")
		require.NoError(t, os.Chmod(uploads, 0o777))
		before, err := os.Stat(uploads)
		require.NoError(t, err)
		kept := func() {
			t.Helper()
			after, err := os.Stat(uploads)
			require.NoError(t, err)
			require.True(t, os.SameFile(before, after))
			require.Equal(t, before.Mode(), after.Mode())
		}

		restore, err := installTestCheckout(project, checkout, backup, deletedByGit(map[string]string{"uploads/.gitkeep": ""}))
		require.NoError(t, err)
		kept()
		require.NoFileExists(t, filesystem.JoinPaths(uploads, ".gitkeep"))
		require.NoError(t, restore())
		kept()
		requireFile(t, project, "uploads/.gitkeep", "")
	})

	t.Run("a file that Git turned into a directory", func(t *testing.T) {
		for _, written := range []bool{false, true} {
			project, checkout, backup := swapDirs(t, map[string]string{"conf": "old file"}, map[string]string{"conf/app": "new"})
			restore, err := installTestCheckout(project, checkout, backup, deletedByGit(map[string]string{"conf": "old file"}))
			require.NoError(t, err)
			requireFile(t, project, "conf/app", "new")
			if written {
				writeTree(t, project, map[string]string{"conf/runtime": "state"})
			}

			require.NoError(t, restore())
			if written {
				// What the failed deployment wrote is worth more than a file Git has.
				requireFile(t, project, "conf/runtime", "state")
			} else {
				requireFile(t, project, "conf", "old file")
			}
		}
	})

	t.Run("a directory that Git turned into a file", func(t *testing.T) {
		project, checkout, backup := swapDirs(t, map[string]string{"a/b/c": "old"}, map[string]string{"a": "new"})
		restore, err := installTestCheckout(project, checkout, backup, deletedByGit(map[string]string{"a/b/c": "old"}))
		require.NoError(t, err)
		requireFile(t, project, "a", "new")

		require.NoError(t, restore())
		requireFile(t, project, "a/b/c", "old")
	})

	t.Run("a restore that cannot finish leaves the previous folder whole", func(t *testing.T) {
		project, checkout, backup := swapDirs(t, old, next)
		restore, err := installTestCheckout(project, checkout, backup, removed)
		require.NoError(t, err)
		// The checkout cannot go back to where it was, so the swap fails.
		writeTree(t, checkout, map[string]string{"in-the-way": ""})

		require.ErrorIs(t, restore(), ErrCheckoutRecovery)
		requireFile(t, backup, "src/old.go", "renamed away")
		requireFile(t, backup, "hooks/run.sh", "hook")
		requireFile(t, backup, "data/db/000", "rows")
	})

	t.Run("a link inside bind mount data stays", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on Windows")
		}
		project, checkout, backup := swapDirs(t, map[string]string{"compose.yaml": "old", "data/shared/.env": "A=1"}, next)
		require.NoError(t, os.MkdirAll(filesystem.JoinPaths(project, "data/app"), 0o700))
		require.NoError(t, os.Symlink("../shared/.env", filesystem.JoinPaths(project, "data/app/.env")))

		_, err := installTestCheckout(project, checkout, backup, removed)
		require.NoError(t, err)
		requireFile(t, project, "data/app/.env", "A=1")
	})
}

func TestRemoveDeletedFiles(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"compose.yaml": "new", "hooks/run.sh": "hook", "conf/edited": "mine", "conf/local": "mine"})

	require.NoError(t, RemoveDeletedFiles(dir, deletedByGit(map[string]string{"hooks/run.sh": "hook", "conf/edited": "theirs", "gone": "x"})))

	require.NoFileExists(t, filesystem.JoinPaths(dir, "hooks/run.sh"))
	require.DirExists(t, filesystem.JoinPaths(dir, "hooks"))
	requireFile(t, dir, "compose.yaml", "new")
	requireFile(t, dir, "conf/edited", "mine")
	requireFile(t, dir, "conf/local", "mine")
}
