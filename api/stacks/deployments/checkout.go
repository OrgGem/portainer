package deployments

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/portainer/portainer/api/filesystem"
)

var (
	// ErrKeepFiles means the files that Git does not manage could not be carried
	// into the new checkout, so nothing was deployed.
	ErrKeepFiles = errors.New("cannot keep the local files of the stack folder")
	// ErrCheckoutRecovery means a swap could not be undone. Both directories are
	// left on disk.
	ErrCheckoutRecovery = errors.New("checkout recovery required")
)

// InstallCheckout puts a fresh Git checkout at project and moves the previous
// directory to backup. Everything that only the previous directory has, such as
// bind mount data, moves into the new one before anything is deployed. A file
// that was removed from Git cannot be told apart from those, so it stays too, as
// it does with a polling update.
//
// restore undoes the swap. Remove backup only after a successful deployment.
func InstallCheckout(project, checkout, backup string) (restore func() error, err error) {
	// Remember what Git put there, so restore can tell it from everything else.
	fromGit := map[string]bool{}
	if err := filepath.WalkDir(checkout, func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(checkout, name)
		fromGit[rel] = true
		return err
	}); err != nil {
		return nil, err
	}

	if err := os.Rename(project, backup); err != nil {
		return nil, err
	}
	if err := os.Rename(checkout, project); err != nil {
		if undo := os.Rename(backup, project); undo != nil {
			return nil, errors.Join(ErrCheckoutRecovery, err, undo)
		}
		return nil, err
	}

	restore = func() error {
		// This also returns the files that a failed deployment created.
		err := moveMissing(project, backup, ".", fromGit)
		if err == nil {
			err = os.Rename(project, checkout)
		}
		if err == nil {
			err = os.Rename(backup, project)
		}
		if err != nil {
			return errors.Join(ErrCheckoutRecovery, err)
		}
		return nil
	}
	if err := moveMissing(backup, project, ".", nil); err != nil {
		return nil, errors.Join(ErrKeepFiles, err, restore())
	}
	return restore, nil
}

// moveMissing moves what from has and to does not, merging the directories that
// both have. The paths in fromGit stay in from. Entries move by rename, so a
// running container keeps the directory it has mounted.
func moveMissing(from, to, dir string, fromGit map[string]bool) error {
	entries, err := os.ReadDir(filesystem.JoinPaths(from, dir))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		rel := filesystem.JoinPaths(dir, entry.Name())
		source, target := filesystem.JoinPaths(from, rel), filesystem.JoinPaths(to, rel)

		// Portainer reads and writes these by path, so a link planted by a
		// container must not reach the next deployment.
		if entry.Type()&fs.ModeSymlink != 0 && (entry.Name() == ".env" || entry.Name() == "stack.env") {
			continue
		}

		if !fromGit[rel] {
			info, err := os.Lstat(target)
			if errors.Is(err, fs.ErrNotExist) {
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					return err
				}
				if err := os.Rename(source, target); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			if entry.IsDir() && !info.IsDir() {
				return fmt.Errorf("%s is a directory in the stack folder but not in Git", rel)
			}
		}

		if entry.IsDir() {
			if err := moveMissing(from, to, rel, fromGit); err != nil {
				return err
			}
		}
	}
	return nil
}
