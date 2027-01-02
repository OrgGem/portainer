package deployments

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/git"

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

// Install puts a fresh Git checkout at project and moves the previous
// directory to backup. Whatever only the previous directory has, such as bind
// mount data, moves into the new one before anything is deployed.
//
// Leave Git deletions behind only if the previous Git blob still matches.
// Without the list every file is kept.
//
// Call restore on failure or Commit on success.
func (c *Checkout) Install(checkout, backup string, files git.CheckoutFiles) (restore func() error, err error) {
	project := c.Folder.Path
	c.backup = backup
	c.staged = newCheckoutRecord()

	// Remember what Git put there, so restore can tell it from everything else.
	fromGit := map[string]bool{}
	if err := filepath.WalkDir(checkout, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(checkout, name)
		if err != nil {
			return err
		}
		fromGit[rel] = true
		if !entry.IsDir() {
			name := filepath.ToSlash(rel)
			id, known := files.Next[name]
			if !known {
				id = blobID(checkout, rel)
			}
			c.staged.Original[rel] = id
		}
		return nil
	}); err != nil {
		return nil, err
	}

	if _, err := os.Lstat(backup); !errors.Is(err, fs.ErrNotExist) {
		return nil, ErrCheckoutRecovery
	}
	c.before, err = c.inspect()
	if err != nil {
		return nil, errors.Join(ErrKeepFiles, err)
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
	c.staged.Daemon = c.before.Daemon
	c.previous = newCheckoutRecord()
	c.previous.Daemon = c.before.Daemon
	c.previous.Owners = c.before.owners(project)
	for rel, id := range c.staged.Original {
		// A new Git file can collide with an untracked upload or a
		// locally edited file. Never use the old file as its own proof.
		if c.previous.covers(rel) {
			if previous, known := files.Previous[filepath.ToSlash(rel)]; known {
				id = previous
			}
			c.previous.Original[rel] = id
		}
	}

	// The files left behind wait next to the checkout, in the staging directory.
	aside := checkout + ".removed"
	var left []string
	undo := func(target string) error {
		// This also returns the files that a failed deployment created.
		err := moveMissing(project, backup, ".", fromGit, &c.staged)
		if err == nil {
			if _, e := os.Lstat(target); !errors.Is(e, fs.ErrNotExist) {
				err = fmt.Errorf("cannot restore checkout to %s", target)
			} else {
				err = os.Rename(project, target)
			}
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
			c.warn(backup, err)
			if target != checkout {
				c.warn(target, err)
			}
			return errors.Join(ErrCheckoutRecovery, err)
		}
		if target != checkout {
			c.retain(target, c.staged)
		}
		return nil
	}

	// Leave Git deletions visible to live mounts. Exclude them from the
	// transfer instead of unlinking them from the old directory.
	skip := map[string]bool{}
	unmounted := map[string]plumbing.Hash{}
	for name, id := range files.Removed {
		rel := filepath.FromSlash(name)
		if !c.previous.covers(rel) {
			unmounted[name] = id
		} else if unchanged(backup, rel, id) {
			for path := rel; path != "."; path = filepath.Dir(path) {
				skip[path] = true
			}
			c.previous.Original[rel] = id
		}
	}
	left, err = setAside(backup, aside, project, unmounted)
	if err == nil {
		err = moveMissing(backup, project, ".", skip, &c.previous)
	}
	if err != nil {
		return nil, errors.Join(ErrKeepFiles, err, undo(checkout))
	}
	return func() error { return undo(c.rollbackTarget(checkout)) }, nil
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
	return !id.IsZero() && blobID(root, rel) == id
}

func blobID(root, rel string) plumbing.Hash {
	if !filepath.IsLocal(rel) || !realParents(root, rel) {
		return plumbing.ZeroHash
	}
	name := filesystem.JoinPaths(root, rel)
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return plumbing.ZeroHash
	}
	file, err := os.Open(name)
	if err != nil {
		log.Warn().Err(err).Msg("cannot verify Git file contents, keeping the file")
		return plumbing.ZeroHash
	}
	defer func() { _ = file.Close() }()
	hasher := plumbing.NewHasher(plumbing.BlobObject, info.Size())
	if _, err := io.Copy(hasher, file); err != nil {
		log.Warn().Err(err).Msg("cannot verify Git file contents, keeping the file")
		return plumbing.ZeroHash
	}
	return hasher.Sum()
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
// both have. Keep entries accessible under a mounted directory even if the
// service is removed from Compose without pruning, or readiness later fails.
func moveMissing(from, to, dir string, fromGit map[string]bool, mounts *checkoutRecord) error {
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

		info, err := os.Lstat(target)
		missing := errors.Is(err, fs.ErrNotExist)
		if !missing && err != nil {
			return err
		}
		if !missing && entry.IsDir() && !info.IsDir() {
			if fromGit[rel] {
				// On restore Git may have turned a file into a directory.
				continue
			}
			return fmt.Errorf("%s is a directory in the stack folder but not in Git", rel)
		}
		if !missing && !entry.IsDir() && !fromGit[rel] && mounts.covers(rel) {
			// A pre-existing collision is not an upload made after rollback.
			mounts.Linked[rel] = true
		}
		if missing && !fromGit[rel] {
			// Moving an entire private data directory preserves its inode and
			// ownership even for a very large volume. A mount on its parent,
			// however, must continue to see the directory entry there.
			if !mounts.covers(dir) && (entry.IsDir() || !mounts.covers(rel)) {
				if err := move(from, to, rel); err != nil {
					return err
				}
				continue
			}
			if !entry.IsDir() {
				if err := ensureParents(from, to, rel); err != nil {
					return err
				}
				if err := linkLocal(from, to, rel); err != nil {
					return err
				}
				mounts.Linked[rel] = true
				continue
			}
		}
		if entry.IsDir() {
			if missing && (mounts.covers(rel) || !fromGit[rel]) {
				if err := copyDirMode(from, to, rel); err != nil {
					return err
				}
			}
			if err := moveMissing(from, to, rel, fromGit, mounts); err != nil {
				return err
			}
		}
	}
	return nil
}
