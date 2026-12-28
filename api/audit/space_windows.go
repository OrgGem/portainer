package audit

import "golang.org/x/sys/windows"

func disk(path string) (int64, int64) {
	var avail, total uint64
	p, err := windows.UTF16PtrFromString(path)
	if err != nil || windows.GetDiskFreeSpaceEx(p, &avail, &total, nil) != nil {
		return 0, 0
	}
	return int64(avail), int64(total)
}
