package deployments

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/pkg/libstack"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/rs/zerolog/log"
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
// directory to backup. Whatever only the previous directory has, such as bind
// mount data, moves into the new one before anything is deployed.
//
// removed lists the files that Git deleted since the previous directory was
// checked out, as git.RemovedFiles returns them. Those are left behind, unless
// something changed them since. Without the list every file is kept.
//
// restore undoes the swap. Remove backup only after a successful deployment.
func InstallCheckout(project, checkout, backup string, removed map[string]plumbing.Hash) (restore func() error, err error) {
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

	// The files left behind wait next to the checkout, in the staging directory.
	aside := checkout + ".removed"
	var left []string
	restore = func() error {
		// This also returns the files that a failed deployment created.
		err := moveMissing(project, backup, ".", fromGit)
		if err == nil {
			err = os.Rename(project, checkout)
		}
		previous := backup
		if err == nil {
			if err = os.Rename(backup, project); err == nil {
				previous = project
			}
		}
		// Only now, so that none of these can keep the folder from coming back.
		// They go back to the previous folder even when the swap failed.
		putBack(aside, previous, left)
		if err != nil {
			return errors.Join(ErrCheckoutRecovery, err)
		}
		return nil
	}

	left, err = setAside(backup, aside, project, removed)
	if err == nil {
		err = moveMissing(backup, project, ".", nil)
	}
	if err != nil {
		return nil, errors.Join(ErrKeepFiles, err, restore())
	}
	return restore, nil
}

// failedCheckoutSuffix names the checkout of a failed deployment that is kept
// next to the stack folder.
const failedCheckoutSuffix = ".failed-"

// KeepMountedCheckout moves the checkout that restore took out of the stack
// folder to where it stays, if containers may have been created from it. Deleting
// it would leave them with a directory that no longer exists. Earlier ones stay
// too, as a deployment that failed part way leaves some containers on them.
func KeepMountedCheckout(folder *libstack.ReplacedFolder, checkout string) {
	if !folder.Mounted {
		return
	}
	kept := filepath.Clean(folder.Path) + failedCheckoutSuffix + filepath.Base(filepath.Dir(checkout))
	if err := os.Rename(checkout, kept); err != nil {
		log.Warn().Err(err).Msg("cannot keep the checkout of the failed deployment")
		return
	}
	log.Warn().Str("path", kept).Msg("keeping the checkout of the failed deployment until one succeeds, containers may mount it")
}

// RemoveFailedCheckouts deletes what KeepMountedCheckout kept, once a later
// deployment has recreated the containers.
func RemoveFailedCheckouts(project string) {
	project = filepath.Clean(project)
	prefix := filepath.Base(project) + failedCheckoutSuffix
	entries, err := os.ReadDir(filepath.Dir(project))
	if err != nil {
		log.Warn().Err(err).Msg("cannot look for checkouts of failed deployments")
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			if err := os.RemoveAll(filesystem.JoinPaths(filepath.Dir(project), entry.Name())); err != nil {
				log.Warn().Err(err).Msg("cannot remove the checkout of a failed deployment")
			}
		}
	}
}

// RemoveDeletedFiles deletes from a stack folder that was updated in place the
// files that Git removed, unless something changed them since. Directories stay,
// as a running container may have one mounted.
func RemoveDeletedFiles(dir string, removed map[string]plumbing.Hash) error {
	var errs []error
	for name, id := range removed {
		if rel := filepath.FromSlash(name); unchanged(dir, rel, id) {
			errs = append(errs, os.Remove(filesystem.JoinPaths(dir, rel)))
		}
	}
	return errors.Join(errs...)
}

// setAside takes the files that Git removed out of the old stack folder, so that
// they are not carried into the checkout. It returns what it moved, even on
// failure. Directories stay, except where the checkout now has a file.
func setAside(old, aside, checkout string, removed map[string]plumbing.Hash) ([]string, error) {
	var taken []string
	for name, id := range removed {
		rel := filepath.FromSlash(name)
		if !unchanged(old, rel, id) {
			continue
		}
		if err := move(old, aside, rel); err != nil {
			return taken, err
		}
		taken = append(taken, rel)
		makeWay(old, checkout, rel)
	}
	return taken, nil
}

// makeWay removes from old the directories that held rel and are now empty, when
// the checkout has a file in place of one of them.
func makeWay(old, checkout, rel string) {
	for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
		if info, err := os.Lstat(filesystem.JoinPaths(checkout, dir)); err != nil || info.IsDir() {
			continue
		}
		for empty := filepath.Dir(rel); ; empty = filepath.Dir(empty) {
			// Remove fails on a directory that still has something in it.
			if os.Remove(filesystem.JoinPaths(old, empty)) != nil || empty == dir {
				return
			}
		}
	}
}

// putBack returns the files that setAside took to the restored folder. One that
// cannot go back is only reported: Git still has it.
func putBack(aside, project string, files []string) {
	for _, rel := range files {
		target := filesystem.JoinPaths(project, rel)
		if info, err := os.Lstat(target); err == nil {
			// Docker makes an empty directory where a mounted file is missing.
			// Anything else there was written since, and is worth more.
			if !info.IsDir() || os.Remove(target) != nil {
				log.Warn().Str("file", rel).Msg("kept what the failed deployment wrote over a file that Git removed")
				continue
			}
		}
		if !realParents(project, rel) {
			log.Warn().Str("file", rel).Msg("cannot return a file that Git removed, its directory is now a link")
			continue
		}
		if err := move(aside, project, rel); err != nil {
			log.Warn().Err(err).Str("file", rel).Msg("cannot return a file that Git removed")
		}
	}
}

// realParents reports whether no directory above rel in root is a link or a
// file. A directory that does not exist yet is fine.
func realParents(root, rel string) bool {
	for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
		info, err := os.Lstat(filesystem.JoinPaths(root, dir))
		if err == nil && !info.IsDir() || err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}

// unchanged reports whether root still has at rel the file that Git put there.
// Links are not followed.
func unchanged(root, rel string, id plumbing.Hash) bool {
	if !filepath.IsLocal(rel) || !realParents(root, rel) {
		return false
	}
	name := filesystem.JoinPaths(root, rel)
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(name)
	if err != nil {
		log.Warn().Err(err).Msg("cannot read a file that Git removed, keeping it")
		return false
	}
	defer func() { _ = file.Close() }()
	hasher := plumbing.NewHasher(plumbing.BlobObject, info.Size())
	if _, err := io.Copy(hasher, file); err != nil {
		log.Warn().Err(err).Msg("cannot read a file that Git removed, keeping it")
		return false
	}
	return hasher.Sum() == id
}

// move renames rel from one tree to the other, creating its parents.
func move(from, to, rel string) error {
	target := filesystem.JoinPaths(to, rel)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.Rename(filesystem.JoinPaths(from, rel), target)
}

// moveMissing moves what from has and to does not, merging the directories that
// both have. The paths in fromGit stay in from. Entries move by rename.
func moveMissing(from, to, dir string, fromGit map[string]bool) error {
	entries, err := os.ReadDir(filesystem.JoinPaths(from, dir))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		rel := filesystem.JoinPaths(dir, entry.Name())
		target := filesystem.JoinPaths(to, rel)

		// Portainer reads and writes these by path, so a link planted by a
		// container must not reach the next deployment.
		if entry.Type()&fs.ModeSymlink != 0 && (entry.Name() == ".env" || entry.Name() == "stack.env") {
			continue
		}

		if !fromGit[rel] {
			info, err := os.Lstat(target)
			if errors.Is(err, fs.ErrNotExist) {
				if err := move(from, to, rel); err != nil {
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
			// On restore, Git may have made a directory out of what the previous
			// folder has as a file. There is nothing to merge into.
			if info, err := os.Lstat(target); err == nil && !info.IsDir() {
				continue
			}
			if err := moveMissing(from, to, rel, fromGit); err != nil {
				return err
			}
		}
	}
	return nil
}
