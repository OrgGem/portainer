package logexport

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// An opt-in directory unique to one approved activation. Data from stopped
// rules stays isolated even if the same alias later links to a new bucket.
type DiskBuffer struct {
	Dir   string
	Limit int64
}

func (t S3Target) Buffer(r Rule) (DiskBuffer, error) {
	root := os.Getenv("PORTAINER_LOG_EXPORT_BUFFER_ROOT")
	if root == "" {
		return DiskBuffer{}, nil
	}
	host := os.Getenv("PORTAINER_LOG_EXPORT_ROOT")
	if !safeRoot.MatchString(root) || root == "/" || filepath.Clean(root) != root || host != "" && (strings.HasPrefix(root+"/", host+"/") || strings.HasPrefix(host+"/", root+"/")) {
		return DiskBuffer{}, ErrStorage
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != root {
		return DiskBuffer{}, ErrStorage
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return DiskBuffer{}, ErrStorage
	}
	mib := int64(300)
	if raw := os.Getenv("PORTAINER_LOG_EXPORT_BUFFER_MIB"); raw != "" {
		mib, err = strconv.ParseInt(raw, 10, 32)
		if err != nil || mib < 300 || mib > 4096 {
			return DiskBuffer{}, ErrStorage
		}
	}
	if r.EnabledAt <= 0 || r.EnabledBy <= 0 || !destinationID.MatchString(r.ID) || r.Version < 1 {
		return DiskBuffer{}, ErrInvalid
	}
	key := fmt.Sprintf("%s/%s/%s/%d/%d/%d", t.Fingerprint(), r.Definition.DestinationID, r.ID, r.Version, r.EnabledAt, r.EnabledBy)
	dir := fmt.Sprintf("%s/s3-%x", root, sha256.Sum256([]byte(key)))
	if err = os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return DiskBuffer{}, ErrStorage
	}
	if info, err = os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return DiskBuffer{}, ErrStorage
	}
	b := DiskBuffer{dir, mib << 20}
	if b.Bytes() < 0 {
		return DiskBuffer{}, ErrStorage
	}
	return b, nil
}

func (b DiskBuffer) Bytes() int64 {
	if b.Dir == "" {
		return 0
	}
	var size int64
	err := filepath.WalkDir(b.Dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return ErrStorage
		}
		info, err := d.Info()
		if err == nil {
			size += info.Size()
		}
		return err
	})
	if err != nil {
		return -1
	}
	return size
}
