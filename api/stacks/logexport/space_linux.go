package logexport

import (
	"os"

	"golang.org/x/sys/unix"
)

func boundedSpace(f *os.File, limit int64) (int64, error) {
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &stat); err != nil {
		return 0, err
	}
	return availableSpace(stat.Bsize, stat.Blocks, stat.Bavail, limit)
}

// Linux uses a 32-bit block size on arm and a 64-bit size on amd64.
func availableSpace[T ~int32 | ~int64](blockSize T, blocks, available uint64, limit int64) (int64, error) {
	size := int64(blockSize)
	if limit <= 0 || size <= 0 || blocks == 0 || blocks > uint64(limit/size) || available > blocks {
		return 0, ErrLimit
	}
	return int64(available) * size, nil
}
