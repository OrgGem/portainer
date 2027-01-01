//go:build !unix

package deployments

import (
	"os"
	"path/filepath"
)

func inheritDirMode(dir *os.File, info os.FileInfo) error {
	return dir.Chmod(info.Mode())
}

func linkEntry(from, to, rel string) error {
	return os.Link(filepath.Join(from, rel), filepath.Join(to, rel))
}
