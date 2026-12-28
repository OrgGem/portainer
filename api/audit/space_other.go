//go:build !windows && !linux && !darwin && !freebsd

package audit

func disk(string) (int64, int64) { return 0, 0 }
