package deployments

import (
	"errors"
	"maps"
	"os"
	"testing"

	"github.com/portainer/portainer/api/git"
	"github.com/portainer/portainer/pkg/libstack"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/stretchr/testify/require"
)

func testCheckout(project string, mounts map[string][]string) *Checkout {
	return &Checkout{
		Folder: &libstack.ReplacedFolder{Path: project},
		inspect: func() (checkoutSnapshot, error) {
			return checkoutSnapshot{Daemon: "test", Mounts: maps.Clone(mounts)}, nil
		},
	}
}

func installTestCheckout(project, checkout, backup string, removed map[string]plumbing.Hash) (func() error, error) {
	return testCheckout(project, nil).Install(checkout, backup, git.CheckoutFiles{Removed: removed})
}

func TestInstallAutomaticKeepsAMountedCheckout(t *testing.T) {
	failed := errors.New("up failed")
	root := t.TempDir()
	project := root + "/1"
	writeTree(t, project, map[string]string{"app.conf": "old"})
	mounts := map[string][]string{}
	deploy := func(rev string, mounted bool, err error) error {
		checkout := root + "/.automatic-" + rev + "/checkout"
		writeTree(t, checkout, map[string]string{"app.conf": "new"})
		state := testCheckout(project, mounts)
		return installAutomatic(state, checkout, git.CheckoutFiles{}, func() error {
			state.Folder.Mounted = mounted
			if mounted {
				mounts[rev] = []string{project}
			}
			return err
		})
	}

	require.ErrorIs(t, deploy("first", false, failed), failed)
	require.NoDirExists(t, project+".failed-.automatic-first")
	requireFile(t, project, "app.conf", "old")

	early := project + ".failed-.automatic-x"
	late := project + ".failed-.automatic-y"
	require.ErrorIs(t, deploy("x", true, failed), failed)
	require.ErrorIs(t, deploy("y", true, failed), failed)
	requireFile(t, early, "app.conf", "new")
	requireFile(t, late, "app.conf", "new")
	requireFile(t, project, "app.conf", "old")
	require.NoError(t, os.WriteFile(early+"/upload", []byte("late"), 0o600))

	delete(mounts, "y")
	require.NoError(t, deploy("retry", true, nil))
	require.NoDirExists(t, late)
	requireFile(t, early, "upload", "late")
	clear(mounts)
	require.NoError(t, deploy("final", true, nil))
	require.NoDirExists(t, early)
	requireFile(t, project, "app.conf", "new")
	requireFile(t, project, "upload", "late")
}

func TestCheckoutRetryConflicts(t *testing.T) {
	root := t.TempDir()
	project, kept := root+"/1", root+"/1.failed-.automatic-failed"
	writeTree(t, project, map[string]string{"data/config": "old"})
	failed := root + "/.automatic-failed/checkout"
	writeTree(t, failed, map[string]string{"data/config": "failed", "data/removed": "Git"})
	mounts := map[string][]string{}
	first := testCheckout(project, mounts)
	restore, err := first.Install(failed, project+".previous-first", git.CheckoutFiles{})
	require.NoError(t, err)
	mounts["app"] = []string{project + "/data"}
	writeTree(t, project, map[string]string{"data/during": "during rollback"})
	require.NoError(t, restore())
	require.Contains(t, first.Note(), kept)
	requireFile(t, kept, "data/during", "during rollback")
	requireFile(t, project, "data/during", "during rollback")
	writeTree(t, kept, map[string]string{
		"data/uploads/new": "late", "data/config": "runtime edit", "data/collision": "from old service",
		"data/.env": "private", "data/stack.env": "private",
	})
	writeTree(t, project, map[string]string{"data/collision": "from current service"})
	next := root + "/.automatic-next/checkout"
	writeTree(t, next, map[string]string{"data/config": "current"})
	retry := testCheckout(project, mounts)
	files := git.CheckoutFiles{Previous: deletedByGit(map[string]string{"data/config": "old"})}
	require.NoError(t, installAutomatic(retry, next, files, func() error {
		delete(mounts, "app")
		return nil
	}))
	require.Contains(t, retry.Note(), kept)
	requireFile(t, project, "data/config", "current")
	requireFile(t, kept, "data/config", "runtime edit")
	requireFile(t, project, "data/collision", "from current service")
	requireFile(t, kept, "data/collision", "from old service")
	requireFile(t, project, "data/uploads/new", "late")
	for _, name := range []string{"removed", ".env", "stack.env"} {
		require.NoFileExists(t, project+"/data/"+name)
	}
}

func TestCheckoutLateWritesAndGitCollisions(t *testing.T) {
	project, checkout, backup := swapDirs(t, map[string]string{
		"data/existing": "locally edited", "data/new": "untracked", "data/delete": "git file", "data/state.lock": "old",
	}, map[string]string{"data/existing": "new Git", "data/new": "new Git"})
	mounts := map[string][]string{"old": {project + "/data"}}
	state := testCheckout(project, mounts)
	files := git.CheckoutFiles{
		Previous: deletedByGit(map[string]string{"data/existing": "old Git", "data/delete": "git file"}),
		Removed:  deletedByGit(map[string]string{"data/delete": "git file"}),
	}
	_, err := state.Install(checkout, backup, files)
	require.NoError(t, err)
	requireFile(t, backup, "data/delete", "git file")
	require.NoFileExists(t, project+"/data/delete")
	requireFile(t, project, "data/state.lock", "old")
	require.NoError(t, os.Remove(project+"/data/state.lock"))
	writeTree(t, backup, map[string]string{"data/late": "written during Up"})
	clear(mounts)
	state.Commit()
	require.Contains(t, state.Note(), backup)
	requireFile(t, backup, "data/existing", "locally edited")
	requireFile(t, backup, "data/new", "untracked")
	requireFile(t, project, "data/existing", "new Git")
	requireFile(t, project, "data/new", "new Git")
	requireFile(t, project, "data/late", "written during Up")
	require.NoFileExists(t, project+"/data/state.lock")
	requireFile(t, backup, "data/state.lock", "old")
}

func TestCheckoutUnverifiedRetention(t *testing.T) {
	for _, scenario := range []string{"inventory unavailable", "daemon changed", "legacy", "invalid record", "direct bind"} {
		t.Run(scenario, func(t *testing.T) {
			project, checkout, backup := swapDirs(t, map[string]string{"app": "old"}, map[string]string{"app": "new"})
			other := project + ".failed-legacy"
			writeTree(t, other, map[string]string{"data/upload": "preserve"})
			mounts := map[string][]string{}
			state := testCheckout(project, mounts)
			_, err := state.Install(checkout, backup, git.CheckoutFiles{})
			require.NoError(t, err)
			switch scenario {
			case "inventory unavailable":
				state.inspect = func() (checkoutSnapshot, error) { return checkoutSnapshot{}, errors.New("offline") }
			case "daemon changed":
				state.inspect = func() (checkoutSnapshot, error) { return checkoutSnapshot{Daemon: "other"}, nil }
			case "invalid record":
				require.NoError(t, os.WriteFile(other+recordSuffix, []byte("{"), 0o600))
			case "direct bind":
				state.retain(other, state.previous)
				mounts["client"] = []string{other + "/data"}
			}
			state.Commit()
			requireFile(t, other, "data/upload", "preserve")
			require.Contains(t, state.Note(), other)
			if scenario == "inventory unavailable" || scenario == "daemon changed" {
				requireFile(t, backup, "app", "old")
				require.Contains(t, state.Note(), backup)
			}
		})
	}
}

func TestCheckoutFailedRenameNeverEntersStaging(t *testing.T) {
	root := t.TempDir()
	project, stage := root+"/1", root+"/.review-x"
	writeTree(t, project, map[string]string{"data/.gitkeep": "old"})
	writeTree(t, stage+"/checkout", map[string]string{"data/.gitkeep": "new"})
	writeTree(t, project+".failed-.review-x", map[string]string{"unrelated": "unrelated"})
	mounts := map[string][]string{}
	state := testCheckout(project, mounts)
	restore, err := state.Install(stage+"/checkout", project+".previous-x", git.CheckoutFiles{})
	require.NoError(t, err)
	mounts["app"] = []string{project + "/data"}
	writeTree(t, project, map[string]string{"data/upload": "new upload"})
	require.ErrorIs(t, restore(), ErrCheckoutRecovery)
	require.NoError(t, os.RemoveAll(stage))
	requireFile(t, project, "data/upload", "new upload")
	requireFile(t, project+".previous-x", "data/.gitkeep", "old")
	requireFile(t, project+".failed-.review-x", "unrelated", "unrelated")
}

func TestCheckoutRefusesSwapWithoutInventory(t *testing.T) {
	project, checkout, backup := swapDirs(t, map[string]string{"data/file": "original"}, map[string]string{"data/file": "new"})
	state := testCheckout(project, nil)
	state.inspect = func() (checkoutSnapshot, error) { return checkoutSnapshot{}, errors.New("offline") }
	_, err := state.Install(checkout, backup, git.CheckoutFiles{})
	require.ErrorIs(t, err, ErrKeepFiles)
	requireFile(t, project, "data/file", "original")
	require.NoDirExists(t, backup)
}

func TestCheckoutPreservesMountedDirectory(t *testing.T) {
	project, checkout, backup := swapDirs(t, map[string]string{
		"data/.gitkeep": "old", "data/private/state": "initial", "uploads/files/a": "large",
	}, map[string]string{"app": "new"})
	require.NoError(t, os.Chmod(project+"/data/private", 0o750))
	before, err := os.Stat(project + "/uploads")
	require.NoError(t, err)
	mounts := map[string][]string{"old": {project + "/data", project + "/uploads"}}
	state := testCheckout(project, mounts)
	_, err = state.Install(checkout, backup, git.CheckoutFiles{Removed: deletedByGit(map[string]string{"data/.gitkeep": "old"})})
	require.NoError(t, err)
	requireFile(t, backup, "data/.gitkeep", "old")
	requireFile(t, backup, "data/private/state", "initial")
	require.NoFileExists(t, project+"/data/.gitkeep")
	requireFile(t, project, "data/private/state", "initial")
	require.True(t, sameEntry(backup+"/data/private/state", project+"/data/private/state"))
	private, err := os.Stat(project + "/data/private")
	require.NoError(t, err)
	original, err := os.Stat(backup + "/data/private")
	require.NoError(t, err)
	require.Equal(t, original.Mode(), private.Mode())
	after, err := os.Stat(project + "/uploads")
	require.NoError(t, err)
	require.True(t, os.SameFile(before, after))
	clear(mounts)
	state.Commit()
	require.NoDirExists(t, backup)
	requireFile(t, project, "data/private/state", "initial")
	requireFile(t, project, "uploads/files/a", "large")
}

func TestCheckoutLateFileDoesNotFollowSymlink(t *testing.T) {
	root := t.TempDir()
	project, stage, kept := root+"/1", root+"/.automatic-bad", root+"/1.failed-.automatic-bad"
	writeTree(t, project, map[string]string{"data/.gitkeep": "old"})
	writeTree(t, stage+"/checkout", map[string]string{"data/.gitkeep": "bad"})
	mounts := map[string][]string{}
	state := testCheckout(project, mounts)
	restore, err := state.Install(stage+"/checkout", project+".previous-bad", git.CheckoutFiles{})
	require.NoError(t, err)
	mounts["app"] = []string{project + "/data"}
	require.NoError(t, restore())
	clear(mounts)
	outside := t.TempDir()
	if err := os.Symlink(outside, project+"/data/sub"); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	writeTree(t, kept, map[string]string{"data/sub/late": "late"})
	require.NoError(t, os.Symlink(outside, kept+"/data/other"))
	writeTree(t, root+"/.automatic-retry/checkout", map[string]string{"data/.gitkeep": "retry"})
	retry := testCheckout(project, mounts)
	require.NoError(t, installAutomatic(retry, root+"/.automatic-retry/checkout", git.CheckoutFiles{}, func() error { return nil }))
	require.NoFileExists(t, outside+"/late")
	requireFile(t, kept, "data/sub/late", "late")
	_, err = os.Lstat(project + "/data/other")
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Contains(t, retry.Note(), kept)
}
