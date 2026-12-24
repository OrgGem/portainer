//go:build !linux

package volumebrowser

import (
	"io"
	"os"
	"syscall"
	"time"
)

type FileEntry struct {
	Name    string `json:"Name"`
	Size    int64  `json:"Size"`
	ModTime int64  `json:"ModTime"`
	Dir     bool   `json:"Dir"`
}

type OpenedFile struct {
	File    *os.File
	Name    string
	Size    int64
	ModTime time.Time
}

func CreateDirectory(_, _, _ string) error {
	return syscall.ENOSYS
}

func WriteFile(_, _, _ string, _ io.Reader) error {
	return syscall.ENOSYS
}

func ReplaceExistingFile(_, _ string, _ io.Reader) error {
	return syscall.ENOSYS
}

func ListDirectory(_, _ string) ([]FileEntry, error) {
	return nil, syscall.ENOSYS
}

func OpenFile(_, _ string) (*OpenedFile, error) {
	return nil, syscall.ENOSYS
}

func Rename(_, _, _ string) error {
	return syscall.ENOSYS
}

func Delete(_, _ string) error {
	return syscall.ENOSYS
}

func OpenRoot(_ string) error {
	return syscall.ENOSYS
}
