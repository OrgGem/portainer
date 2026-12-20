//go:build !linux

package logexport

import (
	"io/fs"
	"os"
)

func singleArchiveFile(info fs.FileInfo) bool {
	return info.Mode().IsRegular()
}

func openArchiveFile(root *os.Root, _ *os.File, name string) (*os.File, error) {
	return root.Open(name)
}
