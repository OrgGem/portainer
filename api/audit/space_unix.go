//go:build linux || darwin || freebsd

package audit

import "golang.org/x/sys/unix"

func disk(path string) (int64, int64) {
	var st unix.Statfs_t
	if unix.Statfs(path, &st) != nil {
		return 0, 0
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize)
}
