package deployments

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"

	portainer "github.com/portainer/portainer/api"
	dockerclient "github.com/portainer/portainer/api/docker/client"
	"github.com/portainer/portainer/pkg/libstack"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/rs/zerolog/log"
)

// Checkout owns one swap, under the stack mutation lock. Docker keeps reporting
// the original source path after a rename. Match container IDs across the swap,
// including stopped containers and services no longer in the Compose model.
type Checkout struct {
	Folder           *libstack.ReplacedFolder
	inspect          func() (checkoutSnapshot, error)
	before           checkoutSnapshot
	previous, staged checkoutRecord
	backup           string
	warnings         []string
}

func NewCheckout(ctx context.Context, factory *dockerclient.ClientFactory, endpoint *portainer.Endpoint, host, project string) *Checkout {
	return &Checkout{
		Folder:  &libstack.ReplacedFolder{Path: filepath.Clean(project)},
		inspect: checkoutInspector(ctx, factory, endpoint, host),
	}
}

const (
	failedCheckoutSuffix   = ".failed-"
	previousCheckoutSuffix = ".previous-"
	recordSuffix           = ".mounts.json"
)

// The record lives outside the tree writable by the application. Original
// identifies files supplied by the checkout, so a retry cannot resurrect
// deleted Git files or silently discard edits to them.
type checkoutRecord struct {
	Name     string
	Daemon   string
	Owners   map[string][]string
	Original map[string]plumbing.Hash
	Linked   map[string]bool
	Manual   bool
}

func newCheckoutRecord() checkoutRecord {
	return checkoutRecord{Original: map[string]plumbing.Hash{}, Linked: map[string]bool{}}
}

func (r *checkoutRecord) covers(rel string) bool {
	if r.Manual && len(r.Owners) == 0 {
		return true
	}
	for _, paths := range r.Owners {
		for _, root := range paths {
			if root == "." || rel == root || strings.HasPrefix(rel, root+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

func (c *Checkout) warn(path string, err error) {
	log.Warn().Err(err).Str("path", path).Msg("checkout retained for bind mount recovery")
	c.warnings = append(c.warnings, path)
}

// Note is safe to include in deployment history. Never include file contents
// or error strings from Docker.
func (c *Checkout) Note() string {
	if len(c.warnings) == 0 {
		return ""
	}
	paths := c.warnings
	if len(paths) > 3 {
		return " Check retained bind mount data at " + strings.Join(paths[:3], ", ") + " and additional paths in the server log."
	}
	return " Check retained bind mount data at " + strings.Join(paths, ", ") + " before cleanup."
}

func (c *Checkout) after() checkoutSnapshot {
	after, err := c.inspect()
	if err != nil || after.Daemon != c.before.Daemon {
		log.Warn().Err(err).Msg("cannot confirm checkout mount owners on the same Docker daemon")
		return checkoutSnapshot{}
	}
	return after
}

// rollbackTarget is chosen before moving any data. Never let an in-use
// checkout pass through the staging directory, even if a later rename fails.
func (c *Checkout) rollbackTarget(checkout string) string {
	after := c.after()
	c.staged.Owners = after.owners(c.Folder.Path)
	for id := range c.staged.Owners {
		if _, old := c.before.Mounts[id]; old {
			delete(c.staged.Owners, id)
		}
	}
	if len(c.staged.Owners) == 0 {
		if !c.Folder.Mounted && after.Daemon != "" {
			return checkout
		}
		// Compose saw a potential mount which Docker cannot identify. Preserve
		// everything and require manual recovery rather than guessing its scope.
		c.staged.Manual = true
	}
	return c.Folder.Path + failedCheckoutSuffix + filepath.Base(filepath.Dir(checkout))
}

func (c *Checkout) retain(dir string, record checkoutRecord) {
	record.Name = filepath.Base(dir)
	maps.DeleteFunc(record.Original, func(rel string, _ plumbing.Hash) bool { return !record.covers(rel) })
	path := dir + recordSuffix
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		err = errors.Join(json.NewEncoder(file).Encode(record), file.Close())
	}
	c.warn(dir, err)
}

func (r *checkoutRecord) inUse(dir string, after checkoutSnapshot) bool {
	if r.Manual || after.Daemon == "" || r.Daemon != after.Daemon || len(after.owners(dir)) > 0 {
		return true
	}
	for id := range r.Owners {
		if _, found := after.Mounts[id]; found || id == "" {
			return true
		}
	}
	return false
}

// Commit runs after Compose and any readiness checks. A successful Up alone
// says nothing about orphans or files written since the previous rollback.
func (c *Checkout) Commit() {
	project := c.Folder.Path
	after := c.after()
	parent, base := filepath.Dir(project), filepath.Base(project)
	entries, err := os.ReadDir(parent)
	if err != nil {
		c.warn(parent, err)
	} else {
		for _, entry := range entries {
			name := entry.Name()
			dir := filepath.Join(parent, name)
			if dir == c.backup || !entry.IsDir() || !(strings.HasPrefix(name, base+failedCheckoutSuffix) || strings.HasPrefix(name, base+previousCheckoutSuffix)) {
				continue
			}
			record, err := readRecord(dir)
			if err != nil || record.inUse(dir, after) {
				c.warn(dir, err)
				continue
			}
			// Claim before the first link. If interrupted, never replay a
			// partial merge and resurrect files deleted by the application.
			manual := dir + recordSuffix + ".manual"
			if err := os.Rename(dir+recordSuffix, manual); err != nil {
				c.warn(dir, err)
				continue
			}
			if err := record.reconcile(dir, project); err != nil {
				c.warn(dir, err)
				continue
			}
			if err := os.Remove(manual); err != nil {
				log.Warn().Err(err).Msg("cannot remove checkout mount record")
			}
		}
	}
	if c.previous.inUse(c.backup, after) {
		c.retain(c.backup, c.previous)
	} else if err := c.previous.reconcile(c.backup, project); err != nil {
		c.previous.Manual = true
		c.retain(c.backup, c.previous)
	}
}

func readRecord(dir string) (checkoutRecord, error) {
	var record checkoutRecord
	path := dir + recordSuffix
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return record, errors.New("missing checkout mount record")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return record, err
	}
	if err := json.Unmarshal(data, &record); err != nil || record.Name != filepath.Base(dir) || record.Owners == nil || record.Original == nil || record.Linked == nil {
		return record, errors.New("invalid checkout mount record")
	}
	return record, nil
}

var errCheckoutConflict = errors.New("bind mount data requires manual recovery")

// Reconcile only after the last owner has gone. Never copy arbitrary files
// into the next build or overwrite an upload made by the replacement service.
func (r *checkoutRecord) reconcile(dir, project string) error {
	if len(r.Owners) != 0 {
		conflict := false
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			if entry.IsDir() || !r.covers(rel) {
				return nil
			}
			if original, ok := r.Original[rel]; ok {
				if !unchanged(dir, rel, original) {
					conflict = true
				}
				return nil
			}
			target := filepath.Join(project, rel)
			// If a replacement deleted or replaced a transferred file (for
			// example a lock or WAL), do not resurrect it as a late upload.
			if r.Linked[rel] {
				if !realParents(project, rel) || !sameEntry(path, target) {
					conflict = true
				}
				return nil
			}
			if entry.Name() == ".env" || entry.Name() == "stack.env" || entry.Name() == ".git" ||
				strings.Contains(filepath.ToSlash("/"+rel), "/.git/") || !entry.Type().IsRegular() ||
				!realParents(project, rel) {
				conflict = true
				return nil
			}
			if err := ensureParents(dir, project, rel); err != nil {
				return err
			}
			if err := linkLocal(dir, project, rel); err != nil {
				conflict = true
			}
			return nil
		})
		if err != nil {
			return err
		}
		if conflict {
			return errCheckoutConflict
		}
	}
	return os.RemoveAll(dir)
}

// Create missing parents from the top down. Never walk through a symlink.
func ensureParents(from, to, rel string) error {
	parent := filepath.Dir(rel)
	if parent == "." {
		return nil
	}
	info, err := os.Lstat(filepath.Join(to, parent))
	if errors.Is(err, fs.ErrNotExist) {
		if err := ensureParents(from, to, parent); err != nil {
			return err
		}
		return copyDirMode(from, to, parent)
	}
	if err != nil || !info.IsDir() {
		return errCheckoutConflict
	}
	return nil
}

func copyDirMode(from, to, rel string) error {
	info, err := os.Lstat(filepath.Join(from, rel))
	if err != nil || !info.IsDir() {
		return errCheckoutConflict
	}
	// Set ownership before publishing into a possibly writable bind. Do
	// not chown an entry that a container might have substituted.
	parent := filepath.Dir(to)
	tmp, err := os.MkdirTemp(parent, ".bind-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	dir, err := os.Open(tmp)
	if err != nil {
		return err
	}
	if err := errors.Join(inheritDirMode(dir, info), dir.Close()); err != nil {
		return err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Rename(filepath.Base(tmp), filepath.Join(filepath.Base(to), rel))
}

// Link publishes a single directory entry without overwriting a concurrent
// writer or copying potentially large data files. Both trees are siblings.
func linkLocal(from, to, rel string) error {
	err := linkEntry(from, to, rel)
	if errors.Is(err, fs.ErrExist) && sameEntry(filepath.Join(from, rel), filepath.Join(to, rel)) {
		return nil
	}
	return err
}

func sameEntry(source, target string) bool {
	a, errA := os.Lstat(source)
	b, errB := os.Lstat(target)
	return errA == nil && errB == nil && os.SameFile(a, b)
}
